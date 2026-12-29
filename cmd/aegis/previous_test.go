package main

import (
	"archive/tar"
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/tests/connectors/notes"
)

// The last commits before M1, before M2, before M2.5, before M3, before M4 and before M5. Their real binaries create the
// installations that are upgraded here, and serve them again afterwards.
const (
	beforeM1 = "dafdd881d2fcb8d151f83e7c3144e5b54aaf3815"
	beforeM2 = "73776697fa342290d966138dd86794f4b95c2687"

	beforePolicies = "9707e4a9f1e7dae0de8420c54d56d11682d5cd67"
	beforeGitHub   = "bc25c8d4211a6fd6ee7cf8af599136503e46acee"
	beforeDailyUse = "30c13e5d33bdeb6ce5e90c95df9f95c8e43ed7af"
	beforeMonths   = "84b60535abbf34d333e13c428e79d8e660376e45"
)

// buildPrevious compiles a previous release from Git history. A missing commit
// fails, because a skipped rollback test looks like a passed one.
func buildPrevious(t *testing.T, commit string) string {
	t.Helper()
	archive := exec.Command("git", "archive", "--format=tar", commit)
	archive.Dir = "../.."
	data, err := archive.Output()
	if err != nil {
		t.Fatalf("%v: run git fetch --depth 1 origin %s", err, commit)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for r := tar.NewReader(bytes.NewReader(data)); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(r)
		if err == nil {
			err = root.MkdirAll(filepath.Dir(h.Name), 0o755)
		}
		if err == nil {
			err = root.WriteFile(h.Name, body, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	name := filepath.Join(dir, "aegis-previous")
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	compile := exec.Command("go", "build", "-o", name, "./cmd/aegis")
	compile.Dir = dir
	if out, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	return name
}

// previous runs the old binary against the database of a lab.
type previous struct {
	t           *testing.T
	binary      string
	config      string
	agent, page string
	token       string
}

func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func newPrevious(t *testing.T, binary string, c Config) *previous {
	t.Helper()
	token, err := c.secret(fileAgentToken)
	if err != nil {
		t.Fatal(err)
	}
	p := &previous{t: t, binary: binary, config: filepath.Join(t.TempDir(), "aegis.json"), agent: freeAddress(t), page: freeAddress(t), token: token}
	// The accepted host names stay, so only the addresses differ.
	c.Agent.Address, c.Management.Address = p.agent, p.page
	// An earlier release refuses the keys that it does not know.
	c.Reviews, c.Notifications = ReviewsConfig{}, nil
	data, err := json.Marshal(c, json.OmitZeroStructFields(true))
	if err != nil {
		t.Fatal(err)
	}
	write(t, p.config, string(data))
	return p
}

func (p *previous) run(args ...string) string {
	p.t.Helper()
	out, err := exec.CommandContext(p.t.Context(), p.binary, append(args, "--config", p.config)...).CombinedOutput()
	if err != nil {
		p.t.Fatalf("previous %v: %v %s", args, err, out)
	}
	return string(out)
}

// serve starts the old gateway and returns a function that stops it.
func (p *previous) serve() (stop func()) {
	p.t.Helper()
	cmd := exec.Command(p.binary, "serve", "--config", p.config)
	out := &bytes.Buffer{}
	cmd.Stdout, cmd.Stderr = &syncWriter{w: out}, &syncWriter{w: out}
	if err := cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	stop = func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	p.t.Cleanup(stop)
	for range 100 {
		if p.send("GET", p.page, "/readyz", managementHost, "").status == 200 {
			return stop
		}
		time.Sleep(100 * time.Millisecond)
	}
	stop()
	p.t.Fatalf("the previous release is not ready: %s", out)
	return nil
}

func (p *previous) send(method, address, path, host, body string, change ...func(*http.Request)) reply {
	p.t.Helper()
	r, err := http.NewRequestWithContext(p.t.Context(), method, "http://"+address+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	r.Host = host
	for _, f := range change {
		f(r)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return reply{}
	}
	defer func() { _ = res.Body.Close() }()
	data, _ := io.ReadAll(res.Body)
	out := reply{status: res.StatusCode, header: res.Header, body: string(data)}
	_ = json.Unmarshal(data, &out.json)
	return out
}

func (p *previous) call(body string, change ...func(*http.Request)) reply {
	p.t.Helper()
	return p.send("POST", p.agent, "/v1/calls", agentHost, body, append([]func(*http.Request){header("Content-Type", "application/json"),
		header("Authorization", "Bearer "+p.token), header("Idempotency-Key", uuid.New().String())}, change...)...)
}

// From the schema and data of the release before M1 to this one. The way
// back ended with migration 6 of M4, because that release accepts only schema
// version 5. It must say so and change nothing.
func TestPreviousRelease(t *testing.T) {
	upgradeAndBack(t, beforeM1, func(c *reviewed, old *previous) {
		for _, args := range [][]string{{"migrate"}, {"serve"}} {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			out, err := exec.CommandContext(ctx, old.binary, append(args, "--config", old.config)...).CombinedOutput()
			cancel()
			if text := string(out); err == nil || !strings.Contains(text, "which this binary does not know") && !strings.Contains(text, "this binary needs") {
				t.Errorf("previous %v: %v %s", args, err, text)
			}
		}
	})
}

// From the last commit before the connectors to this release, back to it,
// and forward again. Only the version that issued a seal can use it.
func TestReleaseBeforeConnectors(t *testing.T) {
	upgradeAndBack(t, beforeM2, serveAgain)
}

// A rollback must still allow a fresh, independently reviewed write.
func (p *previous) freshWrite(c *reviewed, body string) {
	t := c.t
	t.Helper()
	key := header("Idempotency-Key", uuid.New().String())
	r := p.call(body, key)
	want(t, r, 202, "approval_required")
	id := r.json["approval_id"].(string)
	vote := p.send("POST", p.page, "/api/v1/approvals/"+id+"/vote", managementHost, `{"vote":"approve","reason":"matches_ticket"}`, header("Content-Type", "application/json"),
		header("If-Match", `"1"`), header("Origin", origin), header("X-CSRF-Token", c.rita.csrf), func(r *http.Request) { r.AddCookie(c.rita.cookie) })
	if vote.status != 200 {
		t.Fatalf("fresh vote: %d %s", vote.status, vote.body)
	}
	want(t, p.call(body, key, header("Aegis-Approval-ID", id)), 200, "completed")
}

func serveAgain(c *reviewed, old *previous) {
	t := c.t
	t.Helper()
	p := c.ask(closing("INC-1044", 12))
	c.approve(p)
	c.app.close()
	old.run("migrate")
	stop := old.serve()
	want(t, old.call(getBody), 200, "completed")
	want(t, old.call(closing("INC-1044", 12), p.key, header("Aegis-Approval-ID", p.approval)), 409, "approval_invalidated")
	old.freshWrite(c, closing("INC-1044", 12))
	stop()
}

func upgradeAndBack(t *testing.T, commit string, back func(*reviewed, *previous)) {
	binary := buildPrevious(t, commit)
	var old *previous
	c := newReviewed(t, func(config *Config) {
		old = newPrevious(t, binary, *config)
		old.run("migrate")
		old.run("seed")
		path := filepath.Join(t.TempDir(), "changes.json")
		write(t, path, `{"people":[],"integrations":`+ticketsIntegration+`}`)
		if out := old.run("admin", "apply", "--file", path); !strings.Contains(out, "lab-tickets") {
			t.Fatalf("previous apply: %s", out)
		}
		stop := old.serve()
		want(t, old.call(closeBody), 403, "close_forbidden")
		want(t, old.call(getBody), 403, "no_grant")
		stop()
	})
	// This release applied the same integration and found nothing to change.
	if n := c.count(`SELECT max(revision) FROM aegis.integration_revisions`); n != 2 {
		t.Errorf("the upgrade wrote revision %d", n)
	}
	want(t, c.call(getBody), 200, "completed")
	q := c.ask(closing("INC-1043", 3))
	c.approve(q)
	back(c, old)
	c.app.close()

	if done, err := migrate(t.Context(), c.config); err != nil || len(done) != 0 {
		t.Errorf("migrate again: %v %v", done, err)
	}
	c.start()
	want(t, c.resume(q, closing("INC-1043", 3)), 200, "completed")
	want(t, c.call(getBody), 200, "completed")
	c.checkLedger()
}

// The installation got a second connector, with a finished call, an open
// review and rules, and then goes back to the release before the connectors.
// That one refuses the tools it does not know and serves the tickets.
func TestRollbackWithSecondConnector(t *testing.T) {
	binary := buildPrevious(t, beforeM2)
	var old *previous
	s := newShelved(t, func(config *Config) { old = newPrevious(t, binary, *config) })
	body := noteBody(notes.WriteTool, "blue/7")
	want(t, s.call(noteBody(notes.ReadTool, "blue/7")), 200, "completed")
	p, q := s.ask(body), s.ask(closeBody)
	s.approve(p)
	s.approve(q)

	s.app.close()
	stop := old.serve()
	want(t, old.call(getBody), 200, "completed")
	want(t, old.call(closeBody, q.key, header("Aegis-Approval-ID", q.approval)), 409, "approval_invalidated")
	s.sent(1, "GET /shelves/blue/notes/7 read")
	old.freshWrite(s.reviewed, closeBody)
	want(t, old.call(noteBody(notes.ReadTool, "blue/7")), 400, "invalid_request")
	want(t, old.call(body, p.key, header("Aegis-Approval-ID", p.approval)), 400, "invalid_request")
	stop()
	s.sent(2, "GET /shelves/blue/notes/7 read")

	s.start()
	want(t, s.resume(p, body), 200, "completed")
	s.sent(2, "GET /shelves/blue/notes/7 read", "PUT /shelves/blue/notes/7/read write")
	s.checkLedger()
}

// A release before M2 refuses a configuration that names a connector, instead
// of using the target for tickets.
func TestOlderReleaseRefusesConnectorKey(t *testing.T) {
	binary := buildPrevious(t, beforeM2)
	s := newShelved(t)
	old := newPrevious(t, binary, s.config)
	out, err := exec.CommandContext(t.Context(), binary, "serve", "--config", old.config).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "unknown_field") {
		t.Errorf("%v: %s", err, out)
	}
}

// as sends a request of a signed-in person to the console of the old release.
func (p *previous) as(b *browser, path string) reply {
	return p.send("GET", p.page, path, managementHost, "", func(r *http.Request) { r.AddCookie(b.cookie) })
}

// The same from the last commit before conditions, groups and limits.
func TestReleaseBeforeConditions(t *testing.T) { upgradeAndBack(t, beforePolicies, serveAgain) }

// A release that does not know policy/v2 decides nothing while such a
// policy is active, and sends nothing. The way back is a stored revision that it
// knows, published online or offline before it starts.
func TestRollbackWithConditions(t *testing.T) {
	binary := buildPrevious(t, beforePolicies)
	var old *previous
	c := newReviewed(t, roomy, func(config *Config) { old = newPrevious(t, binary, *config) })
	c.grant(c.otto, allowRead, reviewClose)
	known := c.otto.do("GET", "/api/v1/policies/active", "").json["revision"].(string)
	starts := func() (string, bool) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, binary, "serve", "--config", old.config).CombinedOutput()
		return string(out), err == nil || ctx.Err() != nil
	}

	// The old process still runs while the new policy becomes active.
	stop := old.serve()
	want(t, old.call(getBody), 200, "completed")
	c.publishes(c.promised(20))
	body := closing("INC-1043", 3)
	p := c.ask(body)
	c.approve(p)
	sent := c.tickets.Stats().Requests
	want(t, old.call(getBody), 503, "policy_unavailable")
	want(t, old.call(body), 503, "policy_unavailable")
	want(t, old.call(body, p.key, header("Aegis-Approval-ID", p.approval)), 409, "approval_invalidated")
	if n := c.tickets.Stats().Requests; n != sent {
		t.Errorf("the old release sent %d calls", n-sent)
	}
	// It says that it is not ready. The probe repeats an answer for one second.
	for deadline := time.Now().Add(5 * time.Second); old.send("GET", old.page, "/readyz", managementHost, "").status != 503; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("the old release is still ready")
			break
		}
	}
	// Its console still lists events and policies. It cannot say what an agent may
	// do.
	for path, status := range map[string]int{"/api/v1/policies": 200, "/api/v1/events": 200, "/api/v1/agents/" + c.agentID("triage-bot"): 503} {
		if r := old.as(c.otto, path); r.status != status {
			t.Errorf("%s: %d %.300s", path, r.status, r.body)
		}
	}
	stop()
	c.app.close()
	if out, started := starts(); started || !strings.Contains(out, "the active policy cannot be evaluated") {
		t.Fatalf("the old release started: %s", out)
	}
	if n := c.tickets.Stats().Requests; n != sent {
		t.Errorf("the old release sent %d calls", n-sent)
	}

	// Offline, because neither release has to run for it.
	if out, err := c.again(known, c.active(), "otto"); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	stop = old.serve()
	want(t, old.call(getBody), 200, "completed")
	want(t, old.call(getting("INC-1044")), 200, "completed")
	want(t, old.call(body, p.key, header("Aegis-Approval-ID", p.approval)), 409, "approval_invalidated")
	stop()

	// Forward again. The stored policy with conditions can become active again.
	c.start()
	if out, err := c.again("p4", "", ""); err != nil || strings.Contains(out, "wider") || !strings.Contains(out, "stricter") {
		t.Fatalf("%q %v", out, err)
	}
	if out, err := c.again("p4", c.active(), "otto"); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	want(t, c.call(getting("INC-1044")), 403, "no_grant")
	want(t, c.call(getBody), 200, "completed")
	c.checkLedger()
}
