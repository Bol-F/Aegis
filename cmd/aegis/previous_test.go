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
)

// previousRelease is the last commit before M1. Its real binary creates the
// installation that is upgraded here, and serves it again afterwards.
const previousRelease = "dafdd881d2fcb8d151f83e7c3144e5b54aaf3815"

// buildPrevious compiles the previous release from Git history. A missing
// commit fails, because a skipped rollback test looks like a passed one.
func buildPrevious(t *testing.T) string {
	t.Helper()
	archive := exec.Command("git", "archive", "--format=tar", previousRelease)
	archive.Dir = "../.."
	data, err := archive.Output()
	if err != nil {
		t.Fatalf("%v: run git fetch --depth 1 origin %s", err, previousRelease)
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

// M1: from the schema and data of the previous release to this one, one version
// back, and forward again. A review that is open meanwhile survives each step.
func TestPreviousRelease(t *testing.T) {
	binary := buildPrevious(t)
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
	p, q := c.ask(closeBody), c.ask(closing("INC-1043", 1))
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
	if r := c.resume(q, closing("INC-1043", 1)); r.json["decision"] == nil || r.json["reason"] == "approval_invalidated" {
		t.Errorf("the second review: %d %s", r.status, r.body)
	}
	want(t, c.call(getBody), 200, "completed")
	c.checkLedger()
}
