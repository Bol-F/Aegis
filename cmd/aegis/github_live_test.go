package main

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors/github"
)

const (
	sampleIssue  = "bol-f/aegis#6"
	sampleMarker = "AEGIS-SYNTHETIC-ISSUE-TEXT"
	missingIssue = "bol-f/aegis#2147483647"
)

// TestRealIssue uses the production outbound client, system roots and a
// read-only credential. The model and the public test relay are not involved.
func TestRealIssue(t *testing.T) {
	issue, file := os.Getenv("AEGIS_GITHUB_ISSUE"), os.Getenv("AEGIS_GITHUB_TOKEN_FILE")
	if issue == "" && file == "" {
		t.Skip("set AEGIS_GITHUB_ISSUE and AEGIS_GITHUB_TOKEN_FILE to opt in")
	}
	if _, err := github.Tools()[0].Decode([]byte(fmt.Sprintf(`{"issue":%q}`, issue))); err != nil || file == "" {
		t.Fatal("supply a canonical issue and a read-only token file together")
	}
	token, err := os.ReadFile(file)
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		t.Fatal("the token file is unreadable or empty")
	}
	p := liveProtocol(t, issue, strings.TrimSpace(string(token)), TargetConfig{Origin: "https://api.github.com", Public: true})
	checkLiveIssue(p, issue, nil)
}

func liveProtocol(t *testing.T, issue, token string, target TargetConfig, hosts ...string) *protocol {
	t.Helper()
	repository, _, _ := strings.Cut(issue, "#")
	p := newProtocol(t, func(c *Config) {
		c.Agent.Hosts = append(c.Agent.Hosts, hosts...)
		write(t, filepath.Join(c.SecretsDir, "github_read"), token)
		target.Connector = "github@1"
		target.Settings = fmt.Appendf(nil, `{"repositories":[%q]}`, repository)
		target.Credentials = map[string]string{"reader": "github_read"}
		c.Targets = maps.Clone(c.Targets)
		c.Targets["hub"] = target
		c.MCP.Integration = "lab-issues"
	})
	integration := strings.Replace(issuesIntegration, "Synthetic GitHub", "Live GitHub", 1)
	p.apply(`{"people":[],"integrations":` + integration + `}`)
	return p
}

// A model check, when supplied, exercises the same agent before and after
// publication. Only verified fields, counts and fixed reasons go to the log.
func checkLiveIssue(p *protocol, issue string, model func(string, string)) {
	t := p.t
	t.Helper()
	unlisted := "aegis-test/unlisted#1"
	if strings.HasPrefix(issue, "aegis-test/unlisted#") {
		unlisted = "aegis-test/other#1"
	}
	want(t, p.call(issueBody(issue)), 403, "no_grant")
	if model != nil {
		model(issue, "denied")
	}
	if p.grant(p.otto, allowIssue).status != 201 {
		t.Fatal("could not publish the issue.get grant")
	}
	want(t, p.call(issueBody("A"+issue)), 400, "invalid_request")
	want(t, p.call(issueBody(unlisted)), 403, "resource_not_listed")
	if refusedTool(t, p.issue(unlisted)) != "resource_not_listed" {
		t.Fatal("MCP did not refuse the unlisted repository")
	}
	if model != nil {
		model(unlisted, "denied")
	}
	if p.kinds("call.permitted") != 0 {
		t.Fatal("denied or malformed input got a permit")
	}

	key := header("Idempotency-Key", uuid.New().String())
	r := p.call(issueBody(issue), key)
	if r.status != 200 || r.json["reason"] != "completed" || at(r, "result", "issue") != issue {
		t.Fatalf("live REST read failed (HTTP %d, reason %v)", r.status, r.json["reason"])
	}
	result := r.json["result"].(map[string]any)
	state, _ := result["state"].(string)
	if state != "open" && state != "closed" {
		t.Fatal("invalid state")
	}
	if expected := os.Getenv("AEGIS_GITHUB_EXPECT_STATE"); expected != "" && state != expected {
		t.Fatalf("unexpected issue state %s", state)
	}
	for k := range result {
		switch k {
		case "issue", "state", "state_reason", "locked", "updated_at":
		default:
			t.Fatal("unexpected field in metadata-only result")
		}
	}
	again := p.call(issueBody(issue), key)
	if again.status != 200 || again.json["replayed"] != true || again.json["call_id"] != r.json["call_id"] || again.json["result"] != nil {
		t.Fatal("replay did not return only the original receipt")
	}
	want(t, p.call(issueBody(unlisted), key), 409, "idempotency_mismatch")
	m := p.issue(issue)
	data, ok := at(m, "result", "structuredContent").(map[string]any)
	if m.status != 200 || at(m, "result", "isError") != false || !ok || !maps.Equal(result, data) {
		t.Fatal("REST and MCP returned different issue metadata")
	}
	if p.kinds("call.permitted") != 2 || p.kinds("call.succeeded") != 2 {
		t.Fatal("expected exactly one successful permit per protocol")
	}
	t.Logf("REST and MCP agree on %s state, denials and replay verified", state)
	if model != nil {
		model(issue, state)
		model(missingIssue, "missing")
		if p.kinds("call.permitted") != 4 || p.kinds("call.succeeded") != 3 || p.kinds("call.failed") != 1 {
			t.Fatal("unexpected number of model dispatches or outcomes")
		}
	}
	for _, body := range []string{r.body, m.body, p.logs.String()} {
		if strings.Contains(body, sampleMarker) || strings.Contains(body, p.secret("github_read")) {
			t.Fatal("the issue marker or credential reached a response or logs")
		}
	}
	if p.count(`SELECT (SELECT count(*) FROM aegis.events e WHERE e::text LIKE '%AEGIS-SYNTHETIC-ISSUE-TEXT%') +
		(SELECT count(*) FROM aegis.calls c WHERE c::text LIKE '%AEGIS-SYNTHETIC-ISSUE-TEXT%')`) != 0 {
		t.Fatal("the marker reached stored evidence")
	}
	p.checkLedger()
	t.Log("signed ledger verified")
}

// TestLocalAIGitHub uses the public test issue. Neither GitHub credentials
// nor a developer login are needed. Only the gateway sees the relay key.
func TestLocalAIGitHub(t *testing.T) {
	if os.Getenv("AEGIS_GITHUB_QWEN") != "1" {
		t.Skip("set AEGIS_GITHUB_QWEN=1 for the public issue and loopback Ollama")
	}
	key := uuid.New().String()
	target, reads := publicIssueRelay(t, key)
	server := httptest.NewUnstartedServer(nil)
	t.Cleanup(server.Close)
	p := liveProtocol(t, sampleIssue, key, target, server.Listener.Addr().String())
	server.Config.Handler = p.app.agent
	server.Start()
	checkLiveIssue(p, sampleIssue, func(issue, want string) {
		input, err := json.Marshal(map[string]string{"url": server.URL, "token": p.secret(fileAgentToken), "issue": issue, "expected": want})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "python", "-IB", "../../tests/ai/github_issue.py")
		cmd.Stdin = bytes.NewReader(input)
		out, err := cmd.Output()
		if err != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("Qwen check failed for expected %s (exit %v)", want, err)
		}
		t.Logf("Qwen proposed one issue_get and reported %s", want)
	})
	if reads.Load() != 4 {
		t.Fatalf("expected four public GET requests, saw %d", reads.Load())
	}
}

// This test-only TLS relay sends two fixed public paths to api.github.com.
// Construct a new GET, copying no credentials, cookies or client-supplied
// destination. Refuse redirects and proxies. Never log the response body.
func publicIssueRelay(t *testing.T, key string) (TargetConfig, *atomic.Int32) {
	t.Helper()
	var reads atomic.Int32
	client := &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		Timeout:       4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const path = "/repos/bol-f/aegis/issues/"
		if r.Method != "GET" || (r.RequestURI != path+"6" && r.RequestURI != path+"2147483647") ||
			r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
			t.Error("refused unexpected relay request")
			w.WriteHeader(403)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), "GET", "https://api.github.com"+r.RequestURI, nil)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		req.Header.Set("User-Agent", "aegis")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("X-GitHub-Api-Version", r.Header.Get("X-GitHub-Api-Version"))
		reads.Add(1)
		res, err := client.Do(req)
		if err != nil {
			t.Error("GitHub public request failed")
			w.WriteHeader(502)
			return
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, (512<<10)+1))
		if err != nil || len(body) > 512<<10 {
			w.WriteHeader(502)
			return
		}
		if r.RequestURI == path+"6" && (res.StatusCode != 200 || !bytes.Contains(body, []byte(sampleMarker))) ||
			r.RequestURI != path+"6" && res.StatusCode != 404 {
			t.Errorf("unexpected live GitHub status %d or missing marker", res.StatusCode)
		}
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.Close)
	root := filepath.Join(t.TempDir(), "relay.pem")
	write(t, root, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))
	return TargetConfig{Origin: s.URL, RootCA: root, Networks: []string{"127.0.0.0/8"}}, &reads
}
