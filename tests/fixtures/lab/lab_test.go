package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/tests/fixtures/issuer"
)

type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

func lab(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr output
	err := run(t.Context(), args, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func material(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "material")
	if _, _, err := lab(t, "certs", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(data)
	}
	return files
}

func TestCertsCreatesOneCompleteSet(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "material")
	stdout, stderr, err := lab(t, "certs", "--dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	files := snapshot(t, dir)
	want := []string{
		"evidence_tls.crt", "evidence_tls.key", "lab_ca.crt", "mcp_reader.secret", "mcp_stranger.secret", "oidc_console.secret",
		"tickets_read.token", "tickets_tls.crt", "tickets_tls.key", "tickets_write.token", "verifier_client.crt", "verifier_client.key",
	}
	var names []string
	seen := map[string]string{}
	for name, content := range files {
		names = append(names, name)
		if other, repeated := seen[content]; repeated {
			t.Errorf("%s and %s are equal", name, other)
		}
		seen[content] = name
		if filepath.Ext(name) != ".crt" {
			value := strings.TrimSpace(strings.ReplaceAll(content, "\n", ""))
			if strings.Contains(stdout+stderr, value) || strings.Contains(stdout+stderr, "PRIVATE") {
				t.Errorf("the output repeats %s", name)
			}
		}
		if ext := filepath.Ext(name); ext == ".token" || ext == ".secret" {
			if !regexp.MustCompile(`^[0-9a-f]{64}\n$`).MatchString(content) {
				t.Errorf("%s is not a random value", name)
			}
		}
		if runtime.GOOS != "windows" && filepath.Ext(name) != ".crt" {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("%s has mode %v", name, info.Mode().Perm())
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Fatalf("files %v", names)
	}

	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(files["lab_ca.crt"]))
	for _, tc := range []struct {
		name  string
		cn    string
		hosts []string
		usage x509.ExtKeyUsage
	}{
		{"tickets_tls", "tickets", []string{"tickets", "localhost"}, x509.ExtKeyUsageServerAuth},
		{"evidence_tls", "aegis", []string{"aegis", "localhost"}, x509.ExtKeyUsageServerAuth},
		{"verifier_client", "lab-verifier", nil, x509.ExtKeyUsageClientAuth},
	} {
		pair, err := tls.X509KeyPair([]byte(files[tc.name+".crt"]), []byte(files[tc.name+".key"]))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if _, err := pair.Leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{tc.usage}}); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if pair.Leaf.Subject.CommonName != tc.cn || !slices.Equal(pair.Leaf.DNSNames, tc.hosts) || pair.Leaf.IsCA ||
			!slices.Equal(pair.Leaf.ExtKeyUsage, []x509.ExtKeyUsage{tc.usage}) {
			t.Errorf("%s names %q for %v", tc.name, pair.Leaf.Subject.CommonName, pair.Leaf.DNSNames)
		}
		// No key on disk may belong to the CA.
		block, _ := pem.Decode([]byte(files["lab_ca.crt"]))
		authority, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(authority.RawSubjectPublicKeyInfo, pair.Leaf.RawSubjectPublicKeyInfo) {
			t.Errorf("%s uses the CA key", tc.name)
		}
	}

	if stdout, _, err := lab(t, "certs", "--dir", dir); err != nil || !strings.Contains(stdout, "left unchanged") {
		t.Fatalf("second run: %q, %v", stdout, err)
	}
	for name, content := range snapshot(t, dir) {
		if content != files[name] {
			t.Errorf("the second run changed %s", name)
		}
	}
}

func TestCertsRefusesUnusableDirectories(t *testing.T) {
	remove := func(t *testing.T, dir string, names ...string) {
		for _, name := range names {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, tc := range map[string]struct {
		change func(*testing.T, string)
		args   []string
		want   []string
	}{
		"partial set": {
			change: func(t *testing.T, dir string) { remove(t, dir, "tickets_tls.key", "mcp_reader.secret") },
			want:   []string{"incomplete", "tickets_tls.key", "mcp_reader.secret"},
		},
		"single leftover": {
			change: func(t *testing.T, dir string) {
				for file := range snapshot(t, dir) {
					if file != "lab_ca.crt" {
						remove(t, dir, file)
					}
				}
			},
			want: []string{"incomplete", "tickets_write.token"},
		},
		"interrupted run": {
			change: func(t *testing.T, dir string) {
				if err := os.Mkdir(filepath.Join(dir, stagingName), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"interrupted", stagingName},
		},
		"mixed key pair": {
			change: func(t *testing.T, dir string) {
				if err := os.WriteFile(filepath.Join(dir, "evidence_tls.key"), []byte(snapshot(t, dir)["tickets_tls.key"]), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"do not belong together"},
		},
		"other host":     {args: []string{"--tickets-host", "elsewhere"}, want: []string{"tickets_tls.crt cannot be used"}},
		"other verifier": {args: []string{"--verifier-name", "someone"}, want: []string{"verifier_client.crt cannot be used"}},
		"empty secret": {
			change: func(t *testing.T, dir string) {
				if err := os.WriteFile(filepath.Join(dir, "mcp_reader.secret"), []byte("\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"mcp_reader.secret"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := material(t)
			if tc.change != nil {
				tc.change(t, dir)
			}
			_, _, err := lab(t, append([]string{"certs", "--dir", dir}, tc.args...)...)
			if err == nil {
				t.Fatal("the run succeeded")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error %q lacks %q", err, want)
				}
			}
			if strings.Contains(err.Error(), "PRIVATE") {
				t.Error("the error holds key material")
			}
		})
	}
	t.Run("expired", func(t *testing.T) {
		dir := material(t)
		leaves := []leaf{{"tickets_tls", "tickets", []string{"tickets", "localhost"}, x509.ExtKeyUsageServerAuth},
			{"evidence_tls", "aegis", nil, x509.ExtKeyUsageServerAuth}, {"verifier_client", "lab-verifier", nil, x509.ExtKeyUsageClientAuth}}
		if _, err := ensureMaterial(dir, leaves, time.Now().Add(certificateLifetime+time.Hour)); err == nil || !strings.Contains(err.Error(), "expired") {
			t.Fatalf("error %v", err)
		}
	})
}

func TestConcurrentCertsRunsLeaveOneConsistentSet(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			// Losing runs may report that another one is active.
			run(context.Background(), []string{"certs", "--dir", dir}, io.Discard, io.Discard)
		})
	}
	wg.Wait()
	if stdout, _, err := lab(t, "certs", "--dir", dir); err != nil || !strings.Contains(stdout, "left unchanged") {
		t.Fatalf("%q, %v", stdout, err)
	}
}

// background runs a serving mode and returns the addresses that it logged.
func background(t *testing.T, services int, args ...string) (addresses []string, logs *output, stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	logs = &output{}
	done := make(chan error, 1)
	go func() { done <- run(ctx, args, logs, io.Discard) }()
	stopped := false
	stop = func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			return errors.New("the service did not stop")
		}
	}
	t.Cleanup(func() { stop() })
	pattern := regexp.MustCompile(`"msg":"listening".*"address":"([^"]+)"`)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if found := pattern.FindAllStringSubmatch(logs.String(), -1); len(found) == services {
			for _, f := range found {
				addresses = append(addresses, f[1])
			}
			return addresses, logs, stop
		}
		select {
		case err := <-done:
			t.Fatalf("the service stopped: %v", err)
		default:
		}
	}
	t.Fatal("the service did not start")
	return nil, nil, nil
}

func trusting(t *testing.T, dir string) *http.Client {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(snapshot(t, dir)["lab_ca.crt"]))
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "tickets"}, DisableKeepAlives: true}
	return &http.Client{Transport: transport, Timeout: 10 * time.Second}
}

func TestTicketsMode(t *testing.T) {
	dir := material(t)
	at := func(name string) string { return filepath.Join(dir, name) }
	addresses, logs, stop := background(t, 2, "tickets", "--listen", "127.0.0.1:0", "--human-listen", "127.0.0.1:0",
		"--tls-cert", at("tickets_tls.crt"), "--tls-key", at("tickets_tls.key"),
		"--read-token-file", at("tickets_read.token"), "--write-token-file", at("tickets_write.token"))
	token := strings.TrimSpace(snapshot(t, dir)["tickets_read.token"])

	req, err := http.NewRequest("GET", "https://"+addresses[0]+"/incidents/INC-1042", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := trusting(t, dir).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || res.TLS.Version != tls.VersionTLS13 || res.ProtoMajor != 1 {
		t.Fatalf("%s over %s and TLS %x", res.Status, res.Proto, res.TLS.Version)
	}
	if _, _, err := lab(t, "health", "--url", "http://"+addresses[1]+"/healthz"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lab(t, "health", "--url", "http://"+addresses[1]+"/nothing"); err == nil {
		t.Fatal("a 404 counted as healthy")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), token) {
		t.Fatal("the log repeats the credential")
	}
	if !strings.Contains(logs.String(), `"credential":"read"`) || !strings.Contains(logs.String(), `"msg":"stopping"`) {
		t.Fatal("the log lacks the request or the shutdown")
	}
	if _, _, err := lab(t, "health", "--url", "http://"+addresses[1]+"/healthz"); err == nil {
		t.Fatal("the listener survived the shutdown")
	}
}

func TestTicketsModeHosts(t *testing.T) {
	dir := material(t)
	at := func(name string) string { return filepath.Join(dir, name) }
	addresses, _, _ := background(t, 2, "tickets", "--listen", "127.0.0.1:0", "--human-listen", "127.0.0.1:0",
		"--tls-cert", at("tickets_tls.crt"), "--tls-key", at("tickets_tls.key"),
		"--read-token-file", at("tickets_read.token"), "--write-token-file", at("tickets_write.token"),
		"--human-host", "localhost:9443", "--human-host", "tickets.test")
	for host, want := range map[string]int{"localhost:9443": 200, "tickets.test": 200, "attacker.example:9443": 400, addresses[1]: 400} {
		req, err := http.NewRequest("GET", "http://"+addresses[1]+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("host %s: %s", host, res.Status)
		}
	}
	// The container health check uses the listen address, which is not listed.
	if _, _, err := lab(t, "health", "--url", "http://"+addresses[1]+"/healthz"); err != nil {
		t.Error(err)
	}
}

func TestIssuerMode(t *testing.T) {
	dir := material(t)
	at := func(name string) string { return filepath.Join(dir, name) }
	const resource = "https://aegis.test/mcp"
	addresses, logs, stop := background(t, 1, "issuer", "--listen", "127.0.0.1:0", "--issuer-url", "http://issuer.test:9090",
		"--redirect-uri", "http://127.0.0.1:8081/auth/callback", "--resource", resource, "--amr", "lab-operator=pwd",
		"--console-secret-file", at("oidc_console.secret"), "--mcp-secret-file", at("mcp_reader.secret"),
		"--stranger-secret-file", at("mcp_stranger.secret"), "--access-ttl", "90s")
	files := snapshot(t, dir)
	request := func(id, secretFile string) (int, map[string]any) {
		t.Helper()
		form := url.Values{"grant_type": {"client_credentials"}, "resource": {resource}}
		req, err := http.NewRequest("POST", "http://"+addresses[0]+"/token", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(id, strings.TrimSpace(files[secretFile]))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body map[string]any
		if err := json.UnmarshalRead(res.Body, &body); err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, body
	}
	if status, body := request(issuer.ReaderClientID, "mcp_reader.secret"); status != 200 || body["expires_in"] != 90.0 {
		t.Fatalf("reader: %d", status)
	}
	if status, _ := request(issuer.StrangerClientID, "mcp_stranger.secret"); status != 200 {
		t.Fatalf("stranger: %d", status)
	}
	if status, _ := request(issuer.StrangerClientID, "mcp_reader.secret"); status != 401 {
		t.Fatalf("swapped secret: %d", status)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if filepath.Ext(name) == ".secret" && strings.Contains(logs.String(), strings.TrimSpace(content)) {
			t.Errorf("the log repeats %s", name)
		}
	}
}

func TestShutdownDoesNotWaitForAHeldRequest(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	arrived := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	logs := &output{}
	done := make(chan error, 1)
	server := newServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { close(arrived); <-release }), discardLog(), time.Minute)
	go func() { done <- serve(ctx, jsonLog(logs), endpoint{"held", "127.0.0.1:0", server}) }()
	pattern := regexp.MustCompile(`"address":"([^"]+)"`)
	var address string
	for deadline := time.Now().Add(5 * time.Second); address == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if m := pattern.FindStringSubmatch(logs.String()); m != nil {
			address = m[1]
		}
	}
	go http.Get("http://" + address)
	<-arrived
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(shutdownGrace + 5*time.Second):
		t.Fatal("the shutdown waited for the handler")
	}
}

func TestServeReportsAnOccupiedAddress(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	first := endpoint{"first", "127.0.0.1:0", newServer(http.NotFoundHandler(), discardLog(), 0)}
	second := endpoint{"second", taken.Addr().String(), newServer(http.NotFoundHandler(), discardLog(), 0)}
	if err := serve(t.Context(), discardLog(), first, second); err == nil || !strings.Contains(err.Error(), "listen for second") {
		t.Fatalf("error %v", err)
	}
}

func TestProbe(t *testing.T) {
	open := httptest.NewServer(http.NotFoundHandler())
	defer open.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusing := "http://" + closed.Addr().String()
	closed.Close()

	for name, tc := range map[string]struct {
		args []string
		ok   bool
		want string
	}{
		"reachable":                 {[]string{"--url", open.URL}, true, `"cause":"connected","expected":"connected","ok":true`},
		"reachable, stated":         {[]string{"--url", open.URL, "--expect", "connected"}, true, `"ok":true`},
		"reachable but unwanted":    {[]string{"--url", open.URL, "--expect", "timeout,unreachable"}, false, `"cause":"connected","expected":"timeout,unreachable","ok":false`},
		"refused as expected":       {[]string{"--url", refusing, "--expect", "refused"}, true, `"cause":"refused","expected":"refused","ok":true`},
		"refused but wanted":        {[]string{"--url", refusing}, false, `"cause":"refused","expected":"connected","ok":false`},
		"stopped is not isolated":   {[]string{"--url", refusing, "--expect", "timeout,unreachable"}, false, `"cause":"refused"`},
		"misspelled, not isolated":  {[]string{"--url", "http://nothing.invalid", "--expect", "timeout", "--expect", "unreachable"}, false, `"cause":"unresolved","expected":"timeout,unreachable","ok":false`},
		"unresolved as expected":    {[]string{"--url", "https://nothing.invalid/", "--expect", "unresolved"}, true, `"cause":"unresolved"`},
		"one of two is unwanted":    {[]string{"--url", refusing, "--url", open.URL, "--expect", "refused"}, false, `"cause":"connected","expected":"refused","ok":false`},
		"both causes are accepted":  {[]string{"--url", refusing, "--url", "http://nothing.invalid", "--expect", "refused,unresolved"}, true, `"expected":"refused,unresolved","ok":true`},
		"default port of the https": {[]string{"--url", "https://nothing.invalid", "--expect", "unresolved"}, true, `"address":"nothing.invalid:443"`},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, _, err := lab(t, append([]string{"probe"}, tc.args...)...)
			if (err == nil) != tc.ok || !strings.Contains(stdout, tc.want) {
				t.Fatalf("error %v, output %s", err, stdout)
			}
		})
	}
}

func TestCommandLine(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "two.token")
	if err := os.WriteFile(secret, []byte("synthetic-value-one\nsynthetic-value-two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args  []string
		usage bool
		want  string
	}{
		"no mode":         {nil, true, ""},
		"unknown mode":    {[]string{"serve"}, true, "unknown mode"},
		"missing flags":   {[]string{"tickets", "--listen", ":0"}, true, "--human-listen, --tls-cert"},
		"unknown flag":    {[]string{"certs", "--force"}, true, "force"},
		"extra argument":  {[]string{"certs", "--dir", dir, "more"}, true, "more"},
		"certs no dir":    {[]string{"certs"}, true, "--dir"},
		"probe no url":    {[]string{"probe"}, true, "--url"},
		"probe bad url":   {[]string{"probe", "--url", "tickets:8443"}, true, "absolute"},
		"probe bad cause": {[]string{"probe", "--url", "http://127.0.0.1", "--expect", "refused,blocked"}, true, `unknown cause "blocked"`},
		"probe no cause":  {[]string{"probe", "--url", "http://127.0.0.1", "--expect", ""}, true, "unknown cause"},
		"probe old flag":  {[]string{"probe", "--url", "http://127.0.0.1", "--expect-blocked"}, true, "expect-blocked"},
		"health bad url":  {[]string{"health", "--url", "file:///etc/hosts"}, true, "absolute"},
		"excessive hold":  {ticketArgs(secret, "--fault-hold", "1h"), true, "--fault-hold"},
		"two line secret": {ticketArgs(secret), false, "one value on one line"},
		"no secret file":  {ticketArgs(filepath.Join(dir, "none.token")), false, "none.token"},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, err := lab(t, tc.args...)
			if err == nil || errors.Is(err, errUsage) != tc.usage || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v", err)
			}
			if strings.Contains(stdout+stderr+err.Error(), "synthetic-value") {
				t.Fatal("the output repeats a secret")
			}
		})
	}
	if _, stderr, err := lab(t, "issuer", "--help"); !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "-redirect-uri") {
		t.Fatalf("help: %v", err)
	}
}

func ticketArgs(secret string, more ...string) []string {
	return append([]string{"tickets", "--listen", "127.0.0.1:0", "--human-listen", "127.0.0.1:0", "--tls-cert", "none.crt",
		"--tls-key", "none.key", "--read-token-file", secret, "--write-token-file", secret}, more...)
}

func discardLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

func jsonLog(w io.Writer) *slog.Logger { return slog.New(slog.NewJSONHandler(w, nil)) }

func TestLoadReport(t *testing.T) {
	good := []sample{{"200 succeeded completed", 4 * time.Millisecond}, {"200 succeeded completed", 2 * time.Millisecond}, {"403 denied close_forbidden", time.Millisecond}}
	var out bytes.Buffer
	if err := report(&out, good); err != nil || !strings.Contains(out.String(), "4.0") {
		t.Errorf("good calls: %v\n%s", err, out.String())
	}
	if err := report(&out, append(good, sample{"503  overloaded", time.Millisecond})); err == nil || !strings.Contains(err.Error(), "1 of 4") {
		t.Errorf("one refusal: %v", err)
	}
	if report(&out, nil) == nil {
		t.Error("an empty measurement passed")
	}
}
