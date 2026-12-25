package main

import (
	"archive/tar"
	"bytes"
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

// The last commits before M1 and before M2. Their real binaries create the
// installations that are upgraded here, and serve them again afterwards.
const (
	beforeM1 = "dafdd881d2fcb8d151f83e7c3144e5b54aaf3815"
	beforeM2 = "73776697fa342290d966138dd86794f4b95c2687"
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

// M1: from the schema and data of a previous release to this one, back to it,
// and forward again. A review that is open meanwhile survives each step.
func TestPreviousRelease(t *testing.T) { upgradeAndBack(t, beforeM1) }

// M2: the same from the last commit before the connectors.
func TestReleaseBeforeConnectors(t *testing.T) { upgradeAndBack(t, beforeM2) }

func upgradeAndBack(t *testing.T, commit string) {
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
	p, q := c.ask(closeBody), c.ask(closing("INC-1043", 3))
	c.approve(p)
	c.approve(q)

	c.app.close()
	old.run("migrate")
	stop := old.serve()
	want(t, old.call(getBody), 200, "completed")
	want(t, old.call(closeBody, p.key, header("Aegis-Approval-ID", p.approval)), 200, "completed")
	stop()

	if done, err := migrate(t.Context(), c.config); err != nil || len(done) != 0 {
		t.Errorf("migrate again: %v %v", done, err)
	}
	c.start()
	want(t, c.resume(q, closing("INC-1043", 3)), 200, "completed")
	want(t, c.call(getBody), 200, "completed")
	c.checkLedger()
}

// M2: the installation got a second connector, with a finished call, an open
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
	want(t, old.call(closeBody, q.key, header("Aegis-Approval-ID", q.approval)), 200, "completed")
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
