package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/tests/fixtures/issuer"
	"github.com/Bol-F/Aegis/tests/fixtures/tickets"
)

const runbook = "../../docs/OPERATIONS.md"

// host is one machine that follows docs/OPERATIONS.md. It runs the commands of
// that file and knows no others. Only names, paths and ports are its own.
type host struct {
	t       *testing.T
	blocks  map[string]string
	used    map[string]bool
	replace *strings.Replacer
	binary  string
	dir     string
	env     []string
	project string
	tickets *tickets.Server
	issuer  *issuer.Issuer
	client  *http.Client
	page    string // origin of the console
	agent   string
	token   string
	gateway *process
}

var blockFormat = regexp.MustCompile("(?ms)^```sh ([a-z-]+)\n(.*?)^```$")

// place turns a path of the file into one on this machine.
func (h *host) place(text string) string { return h.replace.Replace(text) }

func newHost(t *testing.T) *host {
	t.Helper()
	text := content(t, runbook)
	h := &host{t: t, blocks: map[string]string{}, used: map[string]bool{}, dir: filepath.ToSlash(t.TempDir()), project: "aegis-test-" + strings.ToLower(uuid.New().String()[:8])}
	for _, b := range blockFormat.FindAllStringSubmatch(text, -1) {
		if h.blocks[b[1]] != "" {
			t.Fatalf("two blocks are named %s", b[1])
		}
		h.blocks[b[1]] = b[2]
	}
	for name, block := range h.blocks {
		// A shell goes on after a failed line, so nothing may be overwritten there.
		if _, later, _ := strings.Cut(block, "\n"); strings.Contains("\n"+later, "\ncp ") {
			t.Errorf("block %s overwrites files after a command that may have failed", name)
		}
	}
	if n := strings.Count(text, "```sh"); n != len(h.blocks) {
		t.Fatalf("%d of %d blocks have a name", len(h.blocks), n)
	}

	var err error
	if h.binary, err = os.Executable(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"etc/tls", "etc/secrets", "verifier", "state", "backup"} {
		if err := os.MkdirAll(filepath.Join(h.dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(h.dir, "etc/secrets")); err != nil {
		t.Fatal(err)
	}

	port := func() string { _, p, _ := net.SplitHostPort(freeAddress(t)); return p }
	agent, page, proof, db := port(), port(), port(), port()
	ca, signer := keyPair(t, filepath.Join(h.dir, "etc/tls"), "ca", nil, nil, 0)
	keyPair(t, filepath.Join(h.dir, "etc/tls"), "gateway", ca, signer, x509.ExtKeyUsageServerAuth)
	keyPair(t, filepath.Join(h.dir, "etc/tls"), "database", ca, signer, x509.ExtKeyUsageServerAuth)
	keyPair(t, filepath.Join(h.dir, "etc/tls"), "outside", ca, signer, x509.ExtKeyUsageServerAuth)
	keyPair(t, filepath.Join(h.dir, "verifier"), "aegis-verifier", ca, signer, x509.ExtKeyUsageClientAuth)
	h.copy("etc/tls/ca.crt", "verifier/ca.crt")
	h.copy("verifier/aegis-verifier.crt", "verifier/verifier.crt")
	h.copy("verifier/aegis-verifier.key", "verifier/verifier.key")

	h.page = "https://127.0.0.1:" + page
	h.agent = "https://127.0.0.1:" + agent
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	h.client = &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(h.client.CloseIdleConnections)

	pair, err := tls.LoadX509KeyPair(filepath.Join(h.dir, "etc/tls/outside.crt"), filepath.Join(h.dir, "etc/tls/outside.key"))
	if err != nil {
		t.Fatal(err)
	}
	outside := func(handler func(url string) http.Handler) string {
		s := httptest.NewUnstartedServer(nil)
		s.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
		url := "https://" + s.Listener.Addr().String()
		s.Config.Handler = handler(url)
		s.StartTLS()
		t.Cleanup(s.Close)
		return url
	}
	if h.tickets, err = tickets.New(tickets.Options{ReadToken: readCredential, WriteToken: writeCredential, FaultHold: time.Second}); err != nil {
		t.Fatal(err)
	}
	target := outside(func(string) http.Handler { return h.tickets.API() })
	login := outside(func(url string) http.Handler {
		if h.issuer, err = issuer.New(issuer.Options{IssuerURL: url, Clients: []issuer.Client{issuer.ConsoleClient(clientSecret, h.page+"/auth/callback")}}); err != nil {
			t.Fatal(err)
		}
		return h.issuer.Handler()
	})

	h.replace = strings.NewReplacer(
		"/etc/aegis-verifier", h.dir+"/verifier", "/var/lib/aegis-verifier", h.dir+"/state", "/var/backups/aegis", h.dir+"/backup", "/etc/aegis", h.dir+"/etc",
		"aegis.example.com:8443", "127.0.0.1:"+agent, "aegis.example.com:8444", "127.0.0.1:"+page, "aegis.example.com:8445", "127.0.0.1:"+proof,
		"0.0.0.0:8443", "127.0.0.1:"+agent, "0.0.0.0:8444", "127.0.0.1:"+page, "0.0.0.0:8445", "127.0.0.1:"+proof, "127.0.0.1:8444", "127.0.0.1:"+page,
		// Many databases share the disk of this machine, so a commit can take longer.
		`"mode": "pilot"`, `"mode": "pilot", "limits": {"admission_deadline_ms": 2000}`,
		`"port": 5432`, `"port": `+db, "https://tickets.example.com", target, "https://login.example.com", login, "192.0.2.0/24", "127.0.0.0/8",
		"00000000-0000-0000-0000-000000000000", uuid.New().String(),
		"subject-of-the-operator", "lab-operator", "subject-of-the-reviewer", "lab-reviewer", "subject-of-the-agent-owner", "lab-owner",
		"deploy/compose.pilot.yaml", "deploy/compose.pilot.yaml --project-name "+h.project)
	h.env = append(os.Environ(), asCommand+"=1", "AEGIS_DIR="+h.dir+"/etc", "AEGIS_DB_PORT="+db)
	t.Cleanup(func() { h.lose() })
	return h
}

// lose destroys the database server and its data.
func (h *host) lose() {
	cmd := exec.Command("docker", "compose", "-f", "deploy/compose.pilot.yaml", "--project-name", h.project, "down", "--volumes", "--timeout", "2")
	cmd.Dir, cmd.Env = "../..", h.env
	if out, err := cmd.CombinedOutput(); err != nil {
		h.t.Errorf("remove the database: %v %s", err, out)
	}
}

func (h *host) copy(from, to string) {
	h.t.Helper()
	write(h.t, filepath.Join(h.dir, to), content(h.t, filepath.Join(h.dir, from)))
}

// command prepares one line of the file. A redirection is the only part of a
// shell that the file needs.
func (h *host) command(line string) (cmd *exec.Cmd, finish func()) {
	h.t.Helper()
	words, finish := strings.Fields(line), func() {}
	var in *os.File
	var out *os.File
	for len(words) > 2 && (words[len(words)-2] == "<" || words[len(words)-2] == ">") {
		var err error
		if name := words[len(words)-1]; words[len(words)-2] == "<" {
			in, err = os.Open(name)
		} else {
			out, err = os.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		}
		if err != nil {
			h.t.Fatal(err)
		}
		words = words[:len(words)-2]
	}
	switch words[0] {
	case "aegis":
		words[0] = h.binary
	case "docker":
	default:
		h.t.Fatalf("the test does not know the command %q", line)
	}
	cmd = exec.CommandContext(h.t.Context(), words[0], words[1:]...)
	cmd.Env = h.env
	if words[0] == "docker" {
		cmd.Dir = "../.."
	}
	if in != nil {
		cmd.Stdin = in
	}
	if out != nil {
		cmd.Stdout = out
	}
	return cmd, func() { _, _ = in.Close(), out.Close() }
}

// block returns the commands of a step with the values that a person fills in.
func (h *host) block(name string, values ...string) []string {
	h.t.Helper()
	text, ok := h.blocks[name]
	if !ok {
		h.t.Fatalf("docs/OPERATIONS.md has no block %s", name)
	}
	h.used[name] = true
	return strings.Split(strings.TrimSpace(strings.NewReplacer(values...).Replace(h.place(text))), "\n")
}

// try runs a step and returns what it printed.
func (h *host) try(name string, values ...string) (string, error) {
	h.t.Helper()
	var all strings.Builder
	for _, line := range h.block(name, values...) {
		if first, second, both := strings.Cut(line, " && "); both {
			// The only command that comes first makes a directory that must be new.
			if err := os.Mkdir(strings.TrimPrefix(first, "mkdir "), 0o700); err != nil {
				return all.String(), fmt.Errorf("%s: %w", line, err)
			}
			line = second
		}
		if words := strings.Fields(line); words[0] == "cp" {
			for _, from := range words[1 : len(words)-1] {
				write(h.t, filepath.Join(words[len(words)-1], filepath.Base(from)), content(h.t, from))
			}
			continue
		}
		cmd, finish := h.command(line)
		var out bytes.Buffer
		if cmd.Stdout == nil {
			cmd.Stdout = &out
		}
		cmd.Stderr = &out
		err := cmd.Run()
		finish()
		all.Write(out.Bytes())
		if err != nil {
			return all.String(), fmt.Errorf("%s: %w", line, err)
		}
	}
	return all.String(), nil
}

func (h *host) step(name string, values ...string) string {
	h.t.Helper()
	out, err := h.try(name, values...)
	if err != nil {
		h.t.Fatalf("step %s: %v\n%s", name, err, out)
	}
	return out
}

// process is a command that a service manager keeps running.
type process struct {
	stop func()
	out  *bytes.Buffer
	lock *syncWriter
}

func (s *process) text() string {
	s.lock.mu.Lock()
	defer s.lock.mu.Unlock()
	return s.out.String()
}

func (h *host) keep(name string, values ...string) *process {
	h.t.Helper()
	cmd, _ := h.command(h.block(name, values...)[0])
	s := &process{out: &bytes.Buffer{}}
	s.lock = &syncWriter{w: s.out}
	cmd.Stdout, cmd.Stderr = s.lock, s.lock
	if err := cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	stopped := false
	s.stop = func() {
		if !stopped {
			stopped = true
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	h.t.Cleanup(s.stop)
	return s
}

// eventually waits for something that the file tells a person to wait for.
func (h *host) eventually(what string, ok func() bool) {
	h.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if ok() {
			return
		}
	}
	log := ""
	if h.gateway != nil {
		log = h.gateway.text()
	}
	h.t.Fatalf("still waiting: %s\n%s", what, log)
}

func (h *host) serve() {
	h.t.Helper()
	h.gateway = h.keep("serve")
	h.eventually("the gateway is ready", func() bool { _, err := h.try("ready"); return err == nil })
}

func (h *host) send(method, url, body string, change ...func(*http.Request)) reply {
	h.t.Helper()
	r, err := http.NewRequestWithContext(h.t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, f := range change {
		f(r)
	}
	res, err := h.client.Do(r)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, _ := io.ReadAll(res.Body)
	out := reply{status: res.StatusCode, header: res.Header, body: string(data)}
	_ = json.Unmarshal(data, &out.json)
	return out
}

// as signs a person in to the console and returns how that person asks.
func (h *host) as(subject string) func(method, path, body, etag string) reply {
	h.t.Helper()
	first := h.send("GET", h.page+"/auth/login", "")
	callback, err := h.issuer.SignIn(first.header.Get("Location"), subject)
	if err != nil {
		h.t.Fatalf("%v: %d %s", err, first.status, first.body)
	}
	back := h.send("GET", callback, "", func(r *http.Request) { r.AddCookie(cookies(first)["__Host-aegis_login"]) })
	session := cookies(back)["__Host-aegis_session"]
	if session == nil {
		h.t.Fatalf("sign-in of %s: %d %v", subject, back.status, back.header)
	}
	csrf := ""
	do := func(method, path, body, etag string) reply {
		return h.send(method, h.page+path, body, func(r *http.Request) {
			r.AddCookie(session)
			if method != "GET" {
				r.Header.Set("Origin", h.page)
				r.Header.Set("X-CSRF-Token", csrf)
			}
			if etag != "" {
				r.Header.Set("If-Match", `"`+etag+`"`)
			}
		})
	}
	csrf, _ = do("GET", "/api/v1/me", "", "").json["csrf_token"].(string)
	return do
}

func (h *host) call(token, body string, change ...func(*http.Request)) reply {
	h.t.Helper()
	return h.send("POST", h.agent+"/v1/calls", strings.ReplaceAll(body, "lab-tickets", "tickets"), append([]func(*http.Request){
		header("Authorization", "Bearer "+token), header("Idempotency-Key", uuid.New().String())}, change...)...)
}

// item finds an entry of a list in the console by one of its values.
func item(t *testing.T, r reply, name, value string) map[string]any {
	t.Helper()
	items, _ := r.json["items"].([]any)
	for _, i := range items {
		if m := i.(map[string]any); m[name] == value {
			return m
		}
	}
	t.Fatalf("no %s %s in %d %s", name, value, r.status, r.body)
	return nil
}

// publish makes a policy that lets one agent read, and close after a review.
func (h *host) publish(operator func(method, path, body, etag string) reply, agent string) {
	h.t.Helper()
	integration := item(h.t, operator("GET", "/api/v1/integrations", "", ""), "id", "tickets")["uuid"].(string)
	rule := func(id, tool, effect string) string {
		return fmt.Sprintf(`{"id":"%s","kind":"exact","agent_id":"%s","integration_id":"%s","tool":"%s","effect":"%s","reason":"pilot_%s"}`, id, agent, integration, tool, effect, id)
	}
	active := operator("GET", "/api/v1/policies/active", "", "")
	if r := operator("POST", "/api/v1/policies", `{"document":{"schema":"policy/v1","id":"pilot","rules":[`+rule("read", "incident.get", "allow")+","+rule("close", "incident.close", "require_approval")+`]}}`,
		active.json["etag"].(string)); r.status != 201 {
		h.t.Fatalf("publish: %d %s", r.status, r.body)
	}
}

// M2.7: a pilot is installed from nothing, backed up, loses its database, comes
// back and is maintained with the commands of docs/OPERATIONS.md and no others.
func TestOperations(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	h.used["build"] = true  // It builds the image that the pipeline tests.
	h.used["notify"] = true // TestNotifyCommand runs it against a synthetic service.

	// Install.
	h.step("secrets")
	for name, value := range map[string]string{"oidc_client.secret": clientSecret, "tickets_read.token": readCredential, "tickets_write.token": writeCredential} {
		write(t, filepath.Join(h.dir, "etc/secrets", name), value)
	}
	for from, to := range map[string]string{"pilot.json": "aegis.json", "pilot-records.json": "records.json"} {
		write(t, filepath.Join(h.dir, "etc", to), h.place(content(t, "../../deploy/config/"+from)))
	}
	h.step("database")
	h.step("create")
	h.serve()
	h.copy("etc/secrets/audit_verify.pub", "verifier/audit_verify.pub")
	h.step("verifier-first")
	watching := h.keep("verifier")
	operator := h.as("lab-operator")
	owner := item(t, operator("GET", "/api/v1/people", "", ""), "display_name", "First agent owner")["id"].(string)
	register := func(name string) (id, token string) {
		t.Helper()
		r := operator("POST", "/api/v1/agents", `{"name":"`+name+`","owner_id":"`+owner+`","ttl_hours":24}`, "")
		if r.status != 201 {
			t.Fatalf("register: %d %s", r.status, r.body)
		}
		return r.json["agent"].(map[string]any)["id"].(string), r.json["token"].(string)
	}
	kept, token := register("kept-bot")
	gone, goneToken := register("gone-bot")
	h.publish(operator, kept)
	want(t, h.call(token, getBody), 200, "completed")
	want(t, h.call(goneToken, getBody), 403, "no_grant")

	// The backup holds an approval that nobody used yet. Then the write and a
	// revocation happen, which the backup does not know.
	key := header("Idempotency-Key", uuid.New().String())
	asked := h.call(token, closeBody, key)
	want(t, asked, 202, "approval_required")
	approval := asked.json["approval_id"].(string)
	if r := h.as("lab-reviewer")("POST", "/api/v1/approvals/"+approval+"/vote", `{"vote":"approve","reason":"matches_ticket"}`, "1"); r.status != 200 {
		t.Fatalf("vote: %d %s", r.status, r.body)
	}
	h.step("backup")
	use := func(token string) reply { return h.call(token, closeBody, key, header("Aegis-Approval-ID", approval)) }
	want(t, use(token), 200, "completed")
	set := func(id, status string) {
		t.Helper()
		etag := operator("GET", "/api/v1/agents/"+id, "", "").json["etag"].(string)
		if r := operator("PATCH", "/api/v1/agents/"+id, `{"status":"`+status+`"}`, etag); r.status != 200 {
			t.Fatalf("%s: %d %s", status, r.status, r.body)
		}
	}
	set(gone, "disabled")
	watching.stop()
	h.step("verifier-first") // The saved position is there, so this only checks.
	closed := h.tickets.Stats().Requests

	restore := func() {
		t.Helper()
		h.step("restore")
		h.copy("state/head.json", "backup/head.json")
		shown := h.step("recover-show")
		_, event, _ := strings.Cut(shown, "--confirm ")
		if !strings.Contains(shown, "nothing was changed") || !strings.Contains(shown, "is lost") {
			t.Fatalf("show: %s", shown)
		}
		done := h.step("recover", "EVENT", strings.TrimSpace(event))
		_, rest, _ := strings.Cut(done, "--accept-recovery ")
		code, _, _ := strings.Cut(rest, ",")
		h.step("reapply")
		h.serve()
		if out, err := h.try("unfreeze"); err == nil {
			t.Errorf("dispatch opened before the verifier accepted the copy: %s", out)
		}
		h.step("accept", "CODE", code)
		for name, old := range map[string]string{"the agent of the backup": token, "the disabled agent": goneToken} {
			if r := h.call(old, getBody); r.status == 200 {
				t.Errorf("%s works again: %s", name, r.body)
			}
		}
		h.step("unfreeze")
		operator = h.as("lab-operator")
		for name, old := range map[string]string{"the agent of the backup": token, "the disabled agent": goneToken} {
			want(t, h.call(old, getBody), 401, "unauthenticated")
			if r := use(old); r.status == 200 || r.status == 202 {
				t.Errorf("the used approval with %s: %d %s", name, r.status, r.body)
			}
		}
		h.publish(operator, kept)
		set(kept, "active")
		etag := operator("GET", "/api/v1/agents/"+kept, "", "").json["etag"].(string)
		r := operator("POST", "/api/v1/agents/"+kept+"/rotate", `{"ttl_hours":24}`, etag)
		if r.status != 200 {
			t.Fatalf("rotate: %d %s", r.status, r.body)
		}
		old := token
		token = r.json["token"].(string)
		if r := h.call(old, getBody); r.status != 401 {
			t.Errorf("the old token: %d %s", r.status, r.body)
		}
		want(t, h.call(token, getBody), 200, "completed")
		if r := use(token); r.status == 200 || r.status == 202 {
			t.Errorf("the used approval with the new token: %d %s", r.status, r.body)
		}
		h.step("verifier-first")
		if s := operator("GET", "/api/v1/agents/"+gone, "", "").json["status"]; s != "disabled" {
			t.Errorf("the withdrawn agent is %v", s)
		}
	}

	// The data is lost, and the server still runs.
	h.gateway.stop()
	h.step("set-aside")
	h.step("restore")
	h.step("set-aside") // As if that backup were unusable.
	restore()
	if n := h.tickets.Stats().Requests - closed; n != 1 {
		t.Errorf("%d requests to the target, want the one read", n)
	}

	// The server is lost with its volume.
	h.gateway.stop()
	h.lose()
	h.step("database")
	restore()

	// Upgrade.
	h.gateway.stop()
	h.step("upgrade")

	// Change the secrets.
	h.step("new-secrets")
	if out, err := h.try("new-secrets"); err == nil {
		t.Errorf("a set that an earlier change left is taken for a new one: %s", out)
	}
	h.step("passwords")
	h.serve()
	h.step("verifier-first")
	want(t, h.call(token, getBody), 200, "completed")
	h.gateway.stop()

	h.copy("etc/new/audit_verify.pub", "verifier/audit_verify_2.pub")
	second := []string{"/audit_verify.pub", "/audit_verify.pub --key " + h.dir + "/verifier/audit_verify_2.pub"}
	h.step("keep-keys", "DATE", "1")
	if out, err := h.try("keep-keys", "DATE", "1"); err == nil {
		t.Errorf("old keys can be overwritten: %s", out)
	}
	keys := []string{fileSigningKey, fileVerifyKey, fileBindingKey}
	old := map[string]string{}
	for _, name := range keys {
		old[name] = content(t, filepath.Join(h.dir, "etc/secrets", name))
	}
	_, line, _ := strings.Cut(h.step("rotate-signing"), "forever: ")
	line, _, _ = strings.Cut(line, "\n")
	write(t, filepath.Join(h.dir, "etc/secrets/audit_retired.pub"), line)
	h.step("replace-signing")
	h.serve()
	watching = h.keep("verifier", second...)
	h.eventually("the verifier confirms the new key", func() bool { return strings.Contains(watching.text(), `"verified"`) })
	want(t, h.call(token, getBody), 200, "completed")

	late, another := header("Idempotency-Key", uuid.New().String()), closing("INC-1043", 3)
	want(t, h.call(token, another, late), 202, "approval_required")
	h.gateway.stop()
	watching.stop()
	if out := h.step("rotate-binding"); !strings.Contains(out, "1 open reviews ended") {
		t.Errorf("the binding key: %s", out)
	}
	h.step("replace-binding")
	for _, name := range keys {
		if kept := content(t, filepath.Join(h.dir, "etc/old-1", name)); kept != old[name] || kept == content(t, filepath.Join(h.dir, "etc/secrets", name)) {
			t.Errorf("the old %s is not kept", name)
		}
	}
	h.serve()
	h.step("verifier-first", second...)
	want(t, h.call(token, another, late), 409, "idempotency_mismatch")

	// Repair one event. The damage is the only thing here that no step makes.
	if err := os.Remove(filepath.Join(h.dir, "backup/events.jsonl")); err != nil {
		t.Fatal(err)
	}
	h.step("backup")
	cmd, _ := h.command(h.place(`docker compose -f deploy/compose.pilot.yaml exec -T db psql -U postgres -v ON_ERROR_STOP=1 -d aegis`))
	cmd.Stdin = strings.NewReader(`UPDATE aegis.events SET payload = jsonb_set(payload, '{actor_type}', '"system"') WHERE seq = (SELECT min(seq) FROM aegis.events WHERE kind = 'policy.published')`)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "UPDATE") {
		t.Fatalf("damage: %v %s", err, out)
	}
	out, err := h.try("verifier-first", second...)
	var found struct {
		BadSeq int64  `json:"bad_seq"`
		Status string `json:"status"`
	}
	// The newer events come first and are fine.
	for line := range strings.Lines(out) {
		_ = json.Unmarshal([]byte(line), &found)
	}
	if err == nil || found.Status != "mismatch" || found.BadSeq == 0 {
		t.Fatalf("the damage: %v %s", err, out)
	}
	want(t, h.call(token, getBody), 503, "dispatch_frozen")
	h.step("repair", "EVENT", fmt.Sprint(found.BadSeq))
	h.step("verifier-first", second...)
	h.step("unfreeze")
	want(t, h.call(token, getBody), 200, "completed")
	h.step("verifier-first", second...)

	// Practice a restore beside the running gateway.
	if err := os.Remove(filepath.Join(h.dir, "backup/events.jsonl")); err != nil {
		t.Fatal(err)
	}
	h.step("backup")
	want(t, h.call(token, getBody), 200, "completed")
	h.step("verifier-first", second...)
	h.copy("state/head.json", "backup/head.json")
	drill := content(t, filepath.Join(h.dir, "etc/aegis.json"))
	write(t, filepath.Join(h.dir, "etc/drill.json"), strings.Replace(drill, `"name": "aegis"`, `"name": "aegis_drill"`, 1))
	if out := h.step("drill"); !strings.Contains(out, "is lost") || !strings.Contains(out, "nothing was changed") {
		t.Errorf("the drill: %s", out)
	}
	h.step("drill-end")
	want(t, h.call(token, getBody), 200, "completed")
	h.step("verifier-first", second...)

	// Remove old events. No event here is old, so only the days are different.
	recent := []string{"--keep-days 90", "--keep-days 0"}
	shown := h.step("trim-show", recent...)
	var start, end int64
	if _, err := fmt.Sscanf(shown, "events %d through %d may be removed", &start, &end); err != nil || start != 1 {
		t.Fatalf("what may go: %v %s", err, shown)
	}
	recent = append(recent, "START", fmt.Sprint(start-1), "END", fmt.Sprint(end))
	for _, name := range []string{"trim-archive", "trim-check", "trim"} {
		shown = h.step(name, recent...)
	}
	if !strings.Contains(shown, fmt.Sprintf("%d events through %d were removed", end, end)) {
		t.Errorf("the removal: %s", shown)
	}
	if again := h.step("trim", recent...); !strings.Contains(again, "removed already") {
		t.Errorf("a repeat: %s", again)
	}
	want(t, h.call(token, getBody), 200, "completed")
	h.step("verifier-first", second...)
	h.copy("state/head.json", "backup/head.json")
	if out := h.step("trim-verify", append(recent, "/secrets/audit_verify.pub", "/secrets/audit_verify.pub --key "+h.dir+"/verifier/audit_verify.pub")...); !strings.Contains(out, `"verified"`) {
		t.Errorf("the archive and the rest: %s", out)
	}

	for name := range h.blocks {
		if !h.used[name] {
			t.Errorf("nothing runs the block %s", name)
		}
	}
}

// Each message in the alert list exists in the code with these words.
func TestAlertMessages(t *testing.T) {
	_, list, found := strings.Cut(content(t, runbook), "## Alerts")
	if !found {
		t.Fatal("no alerts")
	}
	var code strings.Builder
	for _, dir := range []string{"../../internal/enforce", "../../internal/manage", "../../internal/connectors", "../../internal/wire", "../../internal/model", "../../internal/notify", "."} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		files = slices.DeleteFunc(files, func(f string) bool { return strings.HasSuffix(f, "_test.go") })
		for _, f := range files {
			code.WriteString(content(t, f))
		}
	}
	n := 0
	for line := range strings.Lines(list) {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cell, _, _ := strings.Cut(strings.TrimPrefix(line, "| "), " | ")
		for i, name := range strings.Split(cell, "`") {
			if i%2 == 1 {
				n++
				if !strings.Contains(code.String(), `"`+name+`"`) {
					t.Errorf("no code logs %q", name)
				}
			}
		}
	}
	if n < 15 {
		t.Errorf("only %d messages checked", n)
	}
}

// M2.7: the example configuration is complete, except for the tenant.
func TestPilotExample(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aegis.json")
	example := content(t, "../../deploy/config/pilot.json")
	write(t, path, example)
	if _, err := loadConfig(path); err == nil || !strings.Contains(err.Error(), "needs tenant_id") {
		t.Errorf("the placeholder: %v", err)
	}
	write(t, path, strings.Replace(example, uuid.Nil().String(), uuid.New().String(), 1))
	c, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != modePilot || c.Database.SSLMode != "verify-full" || c.Agent.TLSCert == "" || c.Management.TLSCert == "" || !c.CheckpointsRequired {
		t.Errorf("not a pilot: %+v", c)
	}
}
