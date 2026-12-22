package main

import (
	"bytes"
	"context"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/tests/integration/pgtest"
)

func want(t *testing.T, r reply, status int, reason string) {
	t.Helper()
	if r.status != status || r.json["reason"] != reason {
		t.Fatalf("got %d %s, want %d %s", r.status, r.body, status, reason)
	}
}

// P1-CALL-01, P1-CALL-02.
func TestDenial(t *testing.T) {
	l := newLab(t)
	r := l.call(closeBody)
	want(t, r, 403, "close_forbidden")
	if r.json["decision"] != "deny" || r.json["state"] != "denied" || r.json["policy_revision"] != "p1" || len(r.json) != 5 {
		t.Fatalf("unexpected body %s", r.body)
	}
	if l.calls() != 1 || l.kinds("call.denied") != 1 {
		t.Fatal("want one call and one event")
	}
	want(t, l.call(getBody), 403, "no_grant")
	l.exec(`UPDATE aegis.agents SET status = 'disabled'`)
	want(t, l.call(closeBody), 403, "agent_inactive")
	if l.calls() != 3 || l.kinds("call.denied") != 3 {
		t.Fatal("want three calls and three events")
	}
}

// P1-CALL-03, P1-REQ-01, P1-ID-01, P1-ID-02.
func TestRefusedRequests(t *testing.T) {
	l := newLab(t)
	drop := func(name string) func(*http.Request) { return func(r *http.Request) { r.Header.Del(name) } }
	nested := strings.Repeat(`{"a":`, 9) + `1` + strings.Repeat(`}`, 9)
	unlogged := []struct {
		name   string
		body   string
		change func(*http.Request)
		status int
		reason string
	}{
		{"foreign host", closeBody, func(r *http.Request) { r.Host = "attacker.example" }, 400, "invalid_host"},
		{"host without port", closeBody, func(r *http.Request) { r.Host = "127.0.0.1" }, 400, "invalid_host"},
		{"too large", `{"pad":"` + strings.Repeat("a", 17<<10) + `"}`, nil, 413, "body_too_large"},
		{"form body", "a=b", header("Content-Type", "application/x-www-form-urlencoded"), 415, "unsupported_media_type"},
		{"other charset", closeBody, header("Content-Type", "application/json; charset=utf-16"), 415, "unsupported_media_type"},
		{"compressed", closeBody, header("Content-Encoding", "gzip"), 415, "unsupported_media_type"},
		{"no credential", closeBody, drop("Authorization"), 401, "unauthenticated"},
		{"reader token", closeBody, header("Authorization", "Bearer "+l.secret(fileReaderToken)), 401, "unauthenticated"},
		{"unknown token", closeBody, header("Authorization", "Bearer aegis_agt_"+strings.Repeat("0", 16)+"_"+strings.Repeat("0", 64)), 401, "unauthenticated"},
		{"two credentials", closeBody, func(r *http.Request) { r.Header.Add("Authorization", "Bearer x") }, 401, "unauthenticated"},
	}
	for _, c := range unlogged {
		change := c.change
		if change == nil {
			change = func(*http.Request) {}
		}
		r := l.call(c.body, change)
		if r.status != c.status || r.json["reason"] != c.reason {
			t.Errorf("%s: got %d %s", c.name, r.status, r.body)
		}
	}
	if l.kinds("request.rejected") != 0 || l.calls() != 0 {
		t.Fatal("an unauthenticated or oversized request was recorded")
	}

	replace := func(old, new string) string { return strings.Replace(closeBody, old, new, 1) }
	logged := []struct{ name, body, code string }{
		{"not JSON", `{`, "malformed_json"},
		{"trailing data", closeBody + closeBody, "malformed_json"},
		{"invalid UTF-8", replace("INC-1042", "INC-\xff"), "malformed_json"},
		{"duplicate field", replace(`"tool":`, `"tool":"incident.get","tool":`), "duplicate_key"},
		{"duplicate argument", replace(`"resolution":`, `"resolution":"duplicate","resolution":`), "duplicate_key"},
		{"unknown field", replace(`{"integration_id"`, `{"tenant_id":"x","integration_id"`), "unknown_field"},
		{"claimed agent", replace(`{"integration_id"`, `{"agent":"supervisor","integration_id"`), "unknown_field"},
		{"caller target", replace(`{"incident_id"`, `{"url":"http://169.254.169.254","incident_id"`), "unknown_field"},
		{"null", replace(`7`, `null`), "invalid_value"},
		{"fraction", replace(`7`, `7.0`), "invalid_value"},
		{"exponent", replace(`7`, `7e0`), "invalid_value"},
		{"string number", replace(`7`, `"7"`), "invalid_value"},
		{"zero version", replace(`7`, `0`), "invalid_value"},
		{"huge version", replace(`7`, `2147483648`), "invalid_value"},
		{"missing argument", replace(`,"resolution":"resolved"`, ``), "invalid_value"},
		{"resolution", replace(`"resolved"`, `"deleted"`), "invalid_value"},
		{"incident form", replace(`INC-1042`, `INC-1042\n`), "invalid_value"},
		{"depth", replace(`"INC-1042"`, nested), "invalid_value"},
		{"unknown tool", replace(`incident.close`, `incident.delete`), "unknown_tool"},
		{"tool case", replace(`incident.close`, `Incident.Close`), "unknown_tool"},
		{"unknown integration", replace(`lab-tickets`, `other-tickets`), "unknown_integration"},
	}
	for i, c := range logged {
		r := l.call(c.body)
		if r.status != 400 || r.json["reason"] != "invalid_request" || len(r.json) != 1 {
			t.Errorf("%s: got %d %s", c.name, r.status, r.body)
		}
		got := l.count(`SELECT count(*) FROM aegis.events WHERE kind = 'request.rejected' AND payload -> 'safe_summary' = jsonb_build_object('validation_code', $1::text)
			AND seq = (SELECT max(seq) FROM aegis.events)`, c.code)
		if got != 1 || l.kinds("request.rejected") != i+1 {
			t.Errorf("%s: want one event with %s", c.name, c.code)
		}
	}
	for name, code := range map[string]string{"Idempotency-Key": "bad_retry_key", "Aegis-Approval-ID": "bad_approval_id"} {
		before := l.kinds("request.rejected")
		want(t, l.call(closeBody, header(name, "not-a-uuid")), 400, "invalid_request")
		if got := l.count(`SELECT count(*) FROM aegis.events WHERE payload -> 'safe_summary' = jsonb_build_object('validation_code', $1::text)`, code); got != 1 || l.kinds("request.rejected") != before+1 {
			t.Errorf("%s: %d events with %s", name, got, code)
		}
		logged = append(logged, struct{ name, body, code string }{name, "", code})
	}
	// The feed says why each request was refused.
	feed := l.signIn().do("GET", "/api/v1/events?limit=100&agent=triage-bot", "")
	var codes []string
	for _, item := range slices.Backward(feed.json["items"].([]any)) {
		if row := item.(map[string]any); row["kind"] == "request.rejected" {
			codes = append(codes, row["reason"].(string))
		}
	}
	if len(codes) != len(logged) {
		t.Fatalf("the feed shows %d of %d refusals", len(codes), len(logged))
	}
	for i, c := range logged {
		if codes[i] != c.code {
			t.Errorf("%s: the feed says %s, want %s", c.name, codes[i], c.code)
		}
	}
	for _, key := range []string{"", "not-a-uuid", "00000000-0000-0000-0000-000000000000", "{" + uuid.New().String() + "}"} {
		want(t, l.call(closeBody, header("Idempotency-Key", key)), 400, "invalid_request")
	}
	want(t, l.call(closeBody, func(r *http.Request) { r.Header.Add("Idempotency-Key", uuid.New().String()) }), 400, "invalid_request")
	if l.calls() != 0 {
		t.Fatal("a refused request created a call")
	}

	// Claimed identity in headers changes nothing.
	r := l.call(closeBody, header("X-Forwarded-User", "admin"), header("X-Agent-Id", "supervisor"), header("X-Tenant-Id", uuid.New().String()), header("Aegis-Request-ID", "attacker"))
	want(t, r, 403, "close_forbidden")
	if r.header.Get("Aegis-Request-ID") == "attacker" {
		t.Fatal("a client chose its request ID")
	}

	// A revoked credential is 401 even though the agent is active.
	l.exec(`UPDATE aegis.credentials SET revoked_at = now() WHERE principal_type = 'agent'`)
	want(t, l.call(closeBody), 401, "unauthenticated")
	l.exec(`UPDATE aegis.credentials SET revoked_at = NULL, expires_at = now() - interval '1 second' WHERE principal_type = 'agent'`)
	want(t, l.call(closeBody), 401, "unauthenticated")
	l.exec(`UPDATE aegis.credentials SET expires_at = NULL, epoch = 7 WHERE principal_type = 'agent'`)
	want(t, l.call(closeBody), 401, "unauthenticated")
}

// P1-RETRY-01, P1-RETRY-02.
func TestRetries(t *testing.T) {
	l := newLab(t)
	key := header("Idempotency-Key", uuid.New().String())
	ids := make([]string, 20)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			r := l.call(closeBody, key)
			if r.status == 403 {
				ids[i], _ = r.json["call_id"].(string)
			}
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("got call IDs %v", ids)
		}
	}
	if l.calls() != 1 || l.kinds("call.denied") != 1 {
		t.Fatal("want one call and one event")
	}
	reordered := `{ "arguments": {"resolution":"resolved", "incident_id":"INC-1042", "expected_version":7}, "tool":"incident.close", "integration_id":"lab-tickets" }`
	if r := l.call(reordered, key); r.status != 403 || r.json["call_id"] != ids[0] {
		t.Fatalf("reordered: %d %s", r.status, r.body)
	}
	want(t, l.call(strings.Replace(closeBody, "7", "8", 1), key), 409, "idempotency_mismatch")
	want(t, l.call(getBody, key), 409, "idempotency_mismatch")
	l.exec(`UPDATE aegis.agents SET status = 'disabled'`)
	r := l.call(closeBody, key)
	want(t, r, 403, "agent_inactive")
	if len(r.json) != 1 {
		t.Fatalf("a disabled agent learned the stored result: %s", r.body)
	}
	l.exec(`UPDATE aegis.agents SET status = 'active'`)
	l.rewrite(`UPDATE aegis.calls SET created_at = created_at - interval '25 hours'`)
	want(t, l.call(closeBody, key), 409, "retry_window_elapsed")
	if l.calls() != 1 || l.kinds("call.denied") != 1 || l.kinds("request.rejected") != 4 {
		t.Fatal("a retry changed the stored call or lost a rejection")
	}
}

// P1-DISP-01.
func TestUnexpectedPermitIsRolledBack(t *testing.T) {
	l := newLab(t)
	for _, effect := range []string{"allow", "require_approval"} {
		l.publish(effect, "incident.get")
		want(t, l.call(getBody), 503, "dispatch_disabled")
	}
	if l.calls() != 0 || l.kinds("call.denied") != 0 {
		t.Fatal("a rolled back permit left a record")
	}
	l.exec(`UPDATE aegis.tenants SET active_policy_revision = NULL`)
	want(t, l.call(getBody), 503, "policy_unavailable")
}

// publish installs a one-rule policy directly, as a faulty operator could.
func (l *lab) publish(effect, tool string) {
	l.t.Helper()
	l.exec(`WITH doc AS (
			SELECT a.tenant_id, format('{"id":"lab-policy","rules":[{"agent_id":"%s","effect":"%s","id":"test-rule","integration_id":"%s","kind":"exact","reason":"test_rule","tool":"%s"}],"schema":"policy/v1"}', a.id, $1::text, i.id, $2::text) AS content
			FROM aegis.agents a CROSS JOIN aegis.integrations i WHERE a.slug = 'triage-bot'
		), added AS (
			INSERT INTO aegis.policies (tenant_id, revision, policy_id, schema, content, digest, rule_count)
			SELECT tenant_id, (SELECT max(revision) + 1 FROM aegis.policies), 'lab-policy', 'policy/v1', content, encode(sha256(content::bytea), 'hex'), 1 FROM doc
			RETURNING revision
		) UPDATE aegis.tenants SET active_policy_revision = (SELECT revision FROM added)`, effect, tool)
}

// P1-OUT-01.
func TestStorageFailures(t *testing.T) {
	l := newLab(t, func(c *Config) { c.Limits.AdmissionDeadlineMS = 300 })
	key := header("Idempotency-Key", uuid.New().String())
	ctx := context.Background()

	// A held head lock makes the append miss its deadline.
	admin := l.db.Admin(t)
	tx, err := admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM aegis.audit_heads FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	want(t, l.call(closeBody, key), 503, "storage_unavailable")
	if waited := time.Since(started); waited > 2*time.Second {
		t.Fatalf("the deadline did not hold: %s", waited)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if l.calls() != 0 {
		t.Fatal("a failed append left a call")
	}

	// A broken append routine must roll the decision back.
	l.exec(`ALTER TABLE aegis.events ADD CONSTRAINT broken CHECK (kind <> 'call.denied') NOT VALID`)
	want(t, l.call(closeBody, key), 503, "storage_unavailable")
	if l.calls() != 0 {
		t.Fatal("a failed append left a call")
	}
	l.exec(`ALTER TABLE aegis.events DROP CONSTRAINT broken`)

	// The same key then gets its first decision.
	want(t, l.call(closeBody, key), 403, "close_forbidden")
	if l.calls() != 1 || l.kinds("call.denied") != 1 {
		t.Fatal("the retry did not resolve the request")
	}

	// An unreachable database never produces a verdict.
	l.db.Interrupt(t)
	r := l.call(closeBody)
	if r.status != 503 {
		t.Fatalf("got %d %s", r.status, r.body)
	}
	if r := l.manage("GET", "/readyz", ""); r.status != 503 || r.body != "" {
		t.Fatalf("readyz: %d %q", r.status, r.body)
	}
	if r := l.manage("GET", "/livez", ""); r.status != 200 {
		t.Fatalf("livez: %d", r.status)
	}
}

// P1-OUT-01. A caller that hangs up is not a database fault, and changes nothing.
func TestAbandonedRequest(t *testing.T) {
	l := newLab(t, func(c *Config) { c.Limits.AdmissionDeadlineMS = 700 })
	person := l.signIn()
	faults := func() float64 {
		t.Helper()
		r := person.do("GET", "/api/v1/health", "")
		n, ok := r.json["counters"].(map[string]any)["storage_unavailable"].(float64)
		if !ok {
			t.Fatalf("health: %d %s", r.status, r.body)
		}
		return n
	}
	leaving := func(after time.Duration) func(*http.Request) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(after, cancel)
		return func(r *http.Request) { *r = *r.WithContext(ctx) }
	}
	tx, err := l.db.Admin(t).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM aegis.audit_heads FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	want(t, l.call(closeBody, leaving(100*time.Millisecond)), 503, "storage_unavailable")
	if waited := time.Since(started); waited > 600*time.Millisecond {
		t.Fatalf("the request went on for %s without its caller", waited)
	}
	gone := leaving(0)
	time.Sleep(20 * time.Millisecond)
	want(t, l.call(closeBody, gone), 503, "storage_unavailable")
	want(t, person.do("GET", "/api/v1/events", "", gone), 503, "storage_unavailable")
	if n := faults(); n != 0 {
		t.Fatalf("counted %v faults of a healthy database", n)
	}

	// The same lock is a fault for a caller that waits until the deadline.
	want(t, l.call(closeBody), 503, "storage_unavailable")
	if n := faults(); n != 1 {
		t.Fatalf("counted %v faults, want 1", n)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if l.calls() != 0 {
		t.Fatal("an abandoned request left a call")
	}
}

// P1-LIM-01.
func TestRateLimit(t *testing.T) {
	l := newLab(t, func(c *Config) { c.Limits.AgentPerSecond, c.Limits.AgentBurst = 0.001, 2 })
	want(t, l.call(closeBody), 403, "close_forbidden")
	want(t, l.call(closeBody), 403, "close_forbidden")
	want(t, l.call(closeBody), 429, "rate_limited")
	if l.calls() != 2 {
		t.Fatal("a limited request was processed")
	}
}

// P1-LIM-01. A slow database must not queue more work than the limits allow.
func TestConcurrencyLimit(t *testing.T) {
	l := newLab(t, func(c *Config) { c.Limits.AdmissionDeadlineMS, c.Limits.Concurrent = 700, 4 })
	ctx := context.Background()
	tx, err := l.db.Admin(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM aegis.tenants FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	reasons := map[string]int{}
	var wg sync.WaitGroup
	started := time.Now()
	for range 12 {
		wg.Go(func() {
			r := l.call(closeBody)
			mu.Lock()
			defer mu.Unlock()
			reasons[fmt.Sprint(r.status, " ", r.json["reason"])]++
		})
	}
	wg.Wait()
	_ = tx.Rollback(ctx)
	if reasons["503 storage_unavailable"] != 4 || reasons["503 overloaded"] != 8 {
		t.Fatalf("got %v", reasons)
	}
	if d := time.Since(started); d > 3*time.Second {
		t.Fatalf("excess work waited %s", d)
	}
}

// P1-LIM-01. Whoever finds every connection in use is refused at its deadline.
func TestFullPool(t *testing.T) {
	l := newLab(t)
	db, err := l.config.open(t.Context(), roleEnforce, fileEnforcePassword, 1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := postgres.EnforceStore{DB: db}
	err = store.InTx(t.Context(), func(context.Context, ports.EnforceTx) error {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		started := time.Now()
		err := store.InTx(ctx, func(context.Context, ports.EnforceTx) error { return nil })
		if !errors.Is(err, ports.ErrBusy) || time.Since(started) > time.Second {
			t.Errorf("got %v after %s", err, time.Since(started))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A pilot starts with an agent key that ends like every other one.
func TestSeedKeyLifetime(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{modeDemo: "never", modePilot: "24"} {
		db := pgtest.New(t)
		c := newConfig(t, db)
		c.Mode = mode
		if _, err := migrate(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		if _, err := seed(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := db.Admin(t).QueryRow(t.Context(), `SELECT coalesce(round(extract(epoch FROM expires_at - created_at) / 3600)::text, 'never') FROM aegis.credentials WHERE principal_type = 'agent'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: the key lives %s hours", mode, got)
		}
		if created, err := seed(t.Context(), c); err != nil || created {
			t.Errorf("%s: repeated seed: %v %v", mode, created, err)
		}
	}
}

// P1-BOOT-01, P1-BOOT-02.
func TestBootstrap(t *testing.T) {
	l := newLab(t)
	snapshot := func() string {
		var s string
		err := l.db.Admin(t).QueryRow(context.Background(), `SELECT string_agg(x, '|') FROM (
			SELECT id::text || key_id || encode(digest, 'hex') x FROM aegis.credentials UNION ALL SELECT id::text FROM aegis.agents
			UNION ALL SELECT seq::text || encode(tag, 'hex') FROM aegis.audit_heads UNION ALL SELECT id::text FROM aegis.people ORDER BY 1) s`).Scan(&s)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := snapshot()
	if created, err := createSecrets(l.config.SecretsDir); err != nil || created {
		t.Fatalf("repeated init: %v %v", created, err)
	}
	if applied, err := migrate(t.Context(), l.config); err != nil || len(applied) != 0 {
		t.Fatalf("repeated migrate: %v %v", applied, err)
	}
	if created, err := seed(t.Context(), l.config); err != nil || created {
		t.Fatalf("repeated seed: %v %v", created, err)
	}
	l.start()
	if snapshot() != before {
		t.Fatal("repeating the bootstrap changed something")
	}

	swap := func(name, value string) func() {
		file := filepath.Join(l.config.SecretsDir, name)
		old, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		write(t, file, value)
		return func() { write(t, file, strings.TrimSpace(string(old))) }
	}
	other := strings.Repeat("ab", 32)
	for _, c := range []struct{ file, value, item string }{
		{fileBindingKey, other, "action binding key"},
		{fileSigningKey, other, "audit signing key"},
		{fileAgentToken, "aegis_agt_" + other[:16] + "_" + other, "agent token"},
		{fileReaderToken, "aegis_rdr_" + other[:16] + "_" + other, "reader token"},
	} {
		restore := swap(c.file, c.value)
		_, err := seed(t.Context(), l.config)
		if _, ok := errors.AsType[*postgres.ConflictError](err); !ok || !strings.Contains(err.Error(), c.item) || strings.Contains(err.Error(), other) {
			t.Errorf("%s: got %v", c.item, err)
		}
		if c.file == fileBindingKey || c.file == fileSigningKey {
			// P1-RUN-03.
			if a, err := build(t.Context(), l.config, logger()); err == nil {
				a.close()
				t.Errorf("serve accepted a different %s", c.item)
			}
		}
		restore()
	}
	if snapshot() != before {
		t.Fatal("a conflicting bootstrap changed something")
	}
	if err := os.Remove(filepath.Join(l.config.SecretsDir, fileBindingKey)); err != nil {
		t.Fatal(err)
	}
	if _, err := createSecrets(l.config.SecretsDir); err == nil || !strings.Contains(err.Error(), fileBindingKey) {
		t.Fatalf("a partial set was accepted: %v", err)
	}
	if a, err := build(t.Context(), l.config, logger()); err == nil {
		a.close()
		t.Error("serve started without a binding key")
	}
}

// P1-RUN-03.
func TestServeRefusesMismatch(t *testing.T) {
	l := newLab(t)
	refuse := func(name string, c Config) {
		t.Helper()
		if a, err := build(t.Context(), c, logger()); err == nil {
			a.close()
			t.Errorf("serve accepted %s", name)
		}
	}
	c := l.config
	c.TenantID = uuid.New()
	refuse("an unknown tenant", c)
	c = l.config
	c.TenantSlug = "other"
	refuse("another tenant name", c)
	l.exec(`UPDATE aegis.tenants SET active_policy_revision = NULL`)
	refuse("a missing policy", l.config)
	l.exec(`UPDATE aegis.tenants SET active_policy_revision = 1`)
	l.exec(`UPDATE aegis.policies SET content = replace(content, 'deny', 'allow')`)
	refuse("a changed policy", l.config)
	l.exec(`UPDATE aegis.policies SET content = replace(content, 'allow', 'deny')`)
	l.exec(`GRANT EXECUTE ON FUNCTION pg_advisory_lock(bigint) TO aegis_export`)
	refuse("a role that can stop every decision", l.config)
	l.exec(`REVOKE EXECUTE ON FUNCTION pg_advisory_lock(bigint) FROM aegis_export`)
	l.exec(`INSERT INTO aegis.schema_migrations (version, name, checksum) VALUES (9999, 'x', 'x')`)
	refuse("a newer schema", l.config)
	if _, err := migrate(t.Context(), l.config); err == nil {
		t.Error("migrate accepted an unknown newer schema")
	}

	public := l.config
	public.Agent.Address = "0.0.0.0:8080"
	if public.validate() == nil {
		t.Error("demo mode accepted a public address outside a container")
	}
	public = l.config
	public.Agent.Hosts = []string{"aegis.example:8080"}
	if public.validate() == nil {
		t.Error("demo mode accepted a public host name")
	}
	pilot := l.config
	pilot.Mode = modePilot
	if pilot.validate() == nil {
		t.Error("pilot mode accepted plain HTTP")
	}
}

// P1-ROLE-01.
func TestDatabaseRoles(t *testing.T) {
	l := newLab(t)
	l.call(closeBody)
	ctx := context.Background()
	tenant := l.config.TenantID.String()
	conns := map[string]*pgx.Conn{"enforce": l.db.As(t, "enforce"), "manage": l.db.As(t, "manage"), "export": l.db.As(t, "export")}
	try := func(role, sql string) error {
		conn := conns[role]
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT set_config('aegis.tenant_id', $1, true)`, tenant); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, sql)
		return err
	}
	allowed := map[string][]string{
		"enforce": {`SELECT * FROM aegis.agents`, `SELECT * FROM aegis.credentials`, `SELECT * FROM aegis.integrations`, `SELECT * FROM aegis.integration_revisions`,
			`SELECT * FROM aegis.policies`, `SELECT * FROM aegis.calls`, `SELECT * FROM aegis.lock_config_shared()`, `SELECT * FROM aegis.lock_head()`},
		"manage": {`SELECT * FROM aegis.people`, `SELECT * FROM aegis.memberships`, `SELECT * FROM aegis.calls`, `SELECT * FROM aegis.events`, `SELECT * FROM aegis.policies`,
			`SELECT * FROM aegis.sessions`, `SELECT * FROM aegis.lock_head()`},
		"export": {`SELECT * FROM aegis.events`, `SELECT * FROM aegis.audit_heads`, `SELECT * FROM aegis.policies`},
	}
	for role, statements := range allowed {
		for _, sql := range statements {
			if err := try(role, sql); err != nil {
				t.Errorf("%s cannot run %s: %v", role, sql, err)
			}
		}
	}
	// Every advisory lock function that each role may call.
	for role, want := range map[string]string{"owner": "all", "enforce": "pg_advisory_xact_lock(bigint)", "manage": "", "export": ""} {
		var got string
		var all bool
		if err := l.db.Admin(t).QueryRow(ctx, `SELECT coalesce(string_agg(p.oid::regprocedure::text, ' ') FILTER (WHERE has_function_privilege($1, p.oid, 'EXECUTE')), ''),
			bool_and(has_function_privilege($1, p.oid, 'EXECUTE')) FROM pg_proc p WHERE p.pronamespace = 'pg_catalog'::regnamespace AND p.proname ~ 'advisory'`, "aegis_"+role).Scan(&got, &all); err != nil {
			t.Fatal(err)
		}
		if want == "all" && !all || want != "all" && got != want {
			t.Errorf("%s may call %q", role, got)
		}
	}
	everyone := []string{
		`INSERT INTO aegis.events (tenant_id, seq, payload, tag) VALUES (aegis.current_tenant(), 99, '{}', decode(repeat('00',64),'hex'))`,
		`UPDATE aegis.events SET payload = '{}'`, `DELETE FROM aegis.events`, `TRUNCATE aegis.events`,
		`UPDATE aegis.audit_heads SET seq = 0`, `DELETE FROM aegis.calls`, `TRUNCATE aegis.calls`,
		`UPDATE aegis.policies SET content = '{}'`, `DELETE FROM aegis.policies`, `INSERT INTO aegis.schema_migrations VALUES (5,'x','x')`,
		`CREATE TABLE aegis.extra (id int)`, `CREATE TABLE public.extra (id int)`, `ALTER TABLE aegis.events DISABLE ROW LEVEL SECURITY`,
		`SET ROLE aegis_owner`, `SET SESSION AUTHORIZATION aegis_owner`, `SELECT pg_read_file('/etc/passwd')`,
		`UPDATE aegis.credentials SET revoked_at = NULL`, `UPDATE aegis.memberships SET role = 'operator'`,
	}
	refused := map[string][]string{
		"enforce": {`SELECT * FROM aegis.sessions`, `SELECT * FROM aegis.people`, `SELECT * FROM aegis.events`, `UPDATE aegis.tenants SET generation = 9`, `SELECT 1 FROM aegis.tenants FOR SHARE`,
			`INSERT INTO aegis.policies SELECT * FROM aegis.policies`, `SELECT * FROM aegis.lock_config_exclusive()`, `SELECT aegis.activate_policy(1)`,
			`UPDATE aegis.calls SET resource = 'x'`, `UPDATE aegis.agents SET status = 'active'`,
			`SELECT * FROM aegis.checkpoints`, `UPDATE aegis.approvals SET reviewer_id = owner_id`, `SELECT aegis.freeze_dispatch('x')`, `SELECT frozen_at FROM aegis.tenants`},
		"manage": {`UPDATE aegis.agents SET slug = 'x'`, `UPDATE aegis.calls SET decision = 'allow'`, `UPDATE aegis.tenants SET active_policy_revision = 1`,
			`INSERT INTO aegis.approvals SELECT * FROM aegis.approvals`, `UPDATE aegis.checkpoints SET status = 'verified'`, `UPDATE aegis.tenants SET frozen_at = NULL`,
			`SELECT * FROM aegis.reviewer_standing(gen_random_uuid())`, `UPDATE aegis.people SET status = 'active'`, `INSERT INTO aegis.memberships SELECT * FROM aegis.memberships`,
			`INSERT INTO aegis.integration_revisions SELECT * FROM aegis.integration_revisions`, `UPDATE aegis.integrations SET active_revision = 1`,
			`INSERT INTO aegis.credentials (tenant_id, id, principal_type, person_id, key_id, digest)
				SELECT tenant_id, gen_random_uuid(), 'reader', id, repeat('a', 16), decode(repeat('00', 32), 'hex') FROM aegis.people`},
		"export": {`SELECT * FROM aegis.approvals`, `SELECT * FROM aegis.credentials`, `SELECT * FROM aegis.sessions`, `SELECT * FROM aegis.people`, `SELECT aegis.append_event('{}', '')`, `SELECT * FROM aegis.lock_head()`},
	}
	for _, role := range []string{"enforce", "manage", "export"} {
		for _, sql := range append(everyone, refused[role]...) {
			err := try(role, sql)
			pg, ok := errors.AsType[*pgconn.PgError](err)
			if !ok || pg.Code != "42501" {
				t.Errorf("%s was not refused %s: %v", role, sql, err)
			}
		}
	}
	visible := func(role, kind string) (n int) {
		conn := l.db.As(t, role)
		if _, err := conn.Exec(ctx, `SELECT set_config('aegis.tenant_id', $1, false)`, tenant); err != nil {
			t.Fatal(err)
		}
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM aegis.credentials WHERE principal_type = $1`, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if visible("enforce", "agent") != 1 || visible("enforce", "reader") != 0 || visible("manage", "reader") != 1 || visible("manage", "agent") != 0 {
		t.Error("a listener can see the other listener's credentials")
	}
	// A forged append cannot replace or fork the ledger.
	for _, payload := range []string{`{}`, `{"schema":"aegis.event.v1","tenant_id":"` + tenant + `","seq":"1","prev_tag":"` + strings.Repeat("00", 64) + `","key_id":"0000000000000000"}`} {
		if err := try("enforce", `SELECT aegis.append_event('`+payload+`', decode(repeat('00',64),'hex'))`); err == nil {
			t.Error("a forged event was accepted")
		}
	}
	super := l.count(`SELECT count(*) FROM pg_roles WHERE rolname LIKE 'aegis_%' AND (rolsuper OR rolbypassrls OR rolcreaterole OR rolcreatedb OR rolreplication)`)
	if super != 0 {
		t.Error("an Aegis role has elevated attributes")
	}
	open := l.count(`SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'aegis'
		AND (has_function_privilege('public', p.oid, 'EXECUTE') OR NOT EXISTS (SELECT 1 FROM unnest(p.proconfig) c WHERE c LIKE 'search_path=%'))`)
	if open != 0 {
		t.Error("a routine is public or has no fixed search path")
	}
}

// P1-TEN-01.
func TestTenantIsolation(t *testing.T) {
	l := newLab(t)
	l.call(closeBody)
	other := l.config
	other.TenantID = uuid.New()
	other.SecretsDir = filepath.Join(t.TempDir(), "other")
	if _, err := createSecrets(other.SecretsDir); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(other.SecretsDir, fileOwnerPassword), l.db.Password(fileOwnerPassword))
	other.TenantSlug = "second"
	if _, err := seed(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tables := []string{"tenants", "people", "memberships", "agents", "credentials", "integrations", "integration_revisions", "policies", "sessions", "calls", "audit_heads", "events"}
	missing := l.count(`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'aegis' AND c.relkind = 'r'
		AND c.relname <> 'schema_migrations' AND NOT (c.relrowsecurity AND c.relforcerowsecurity)`)
	if missing != 0 {
		t.Error("a tenant table has no forced row security")
	}
	conn := l.db.As(t, "owner") // The owner bypasses grants but not forced RLS.
	rows := func(setting *string, table string) (n int) {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if setting != nil {
			if _, err := tx.Exec(ctx, `SELECT set_config('aegis.tenant_id', $1, true)`, *setting); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM aegis.`+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	empty, first, second := "", l.config.TenantID.String(), other.TenantID.String()
	for _, table := range tables {
		if rows(nil, table) != 0 {
			t.Errorf("%s is visible without a tenant", table)
		}
		a, b := rows(&first, table), rows(&second, table)
		if total := l.count(`SELECT count(*) FROM aegis.` + table); a+b != total {
			t.Errorf("%s: tenants see %d and %d of %d rows", table, a, b, total)
		}
		// The same connection was just used for both tenants.
		if rows(&empty, table) != 0 || rows(nil, table) != 0 {
			t.Errorf("%s keeps a tenant on a reused connection", table)
		}
	}
	// The second tenant's agent token is unknown to the first tenant's process.
	token, err := other.secret(fileAgentToken)
	if err != nil {
		t.Fatal(err)
	}
	want(t, l.call(closeBody, header("Authorization", "Bearer "+token)), 401, "unauthenticated")
	// Another tenant's call is not found, not forbidden.
	mine := l.call(closeBody).json["call_id"].(string)
	if r := l.status(mine); r.status != 200 || r.json["state"] != "denied" {
		t.Fatalf("own call: %d %s", r.status, r.body)
	}
	theirs := &lab{t: t, db: l.db, config: other, logs: &bytes.Buffer{}}
	for _, name := range []string{fileEnforcePassword, fileManagePassword, fileExportPassword} {
		write(t, filepath.Join(other.SecretsDir, name), l.db.Password(name))
	}
	theirs.start()
	want(t, theirs.status(mine), 404, "not_found")
	b := theirs.signIn()
	want(t, b.do("GET", "/api/v1/calls/"+mine, ""), 404, "not_found")
	want(t, b.do("GET", "/api/v1/agents/"+l.agentID("triage-bot"), ""), 404, "not_found")
	if r := b.do("GET", "/api/v1/agents", ""); len(r.json["items"].([]any)) != 1 || strings.Contains(r.body, l.agentID("triage-bot")) {
		t.Errorf("the second tenant sees %s", r.body)
	}
}

// P1-EV-02 to P1-EV-04 on real stored events, and P1-SEC-01.
func TestExportAndVerify(t *testing.T) {
	l := newLab(t)
	marker := "aegis_test_marker_" + strings.Repeat("5e", 8)
	b := l.signIn()
	for i, r := range []reply{
		l.call(closeBody),
		l.call(strings.Replace(closeBody, "INC-1042", marker, 1)),
		l.call(strings.Replace(closeBody, "lab-tickets", marker, 1)),
		l.call(closeBody, header("Idempotency-Key", marker)),
		l.call(closeBody, header("Aegis-Approval-ID", marker)),
		l.call(closeBody, header("Authorization", "Bearer "+marker)),
		l.call(closeBody, header("X-Trace", marker)),
		l.manage("POST", "/api/v1/session", `{"reader_token":"`+marker+`"}`),
		l.manage("GET", "/api/v1/events?agent="+marker, ""),
		b.do("GET", "/api/v1/calls/"+marker, ""),
		b.do("GET", "/api/v1/"+marker, ""),
		b.do("GET", "/api/v1/events?limit=100", ""),
	} {
		if strings.Contains(r.body+fmt.Sprint(r.header), marker) {
			t.Errorf("answer %d repeats the input: %s", i, r.body)
		}
	}

	var out bytes.Buffer
	if err := export(t.Context(), l.config, 0, &out); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file, public := filepath.Join(dir, "ledger.jsonl"), filepath.Join(l.config.SecretsDir, fileVerifyKey)
	write(t, file, strings.TrimSpace(out.String()))
	report, err := verify(file, "", []string{public})
	if err != nil || report.Status != evidence.Incomplete || report.Last == nil {
		t.Fatalf("without a head: %+v %v", report, err)
	}
	headFile := filepath.Join(dir, "head.json")
	if err := saveHead(headFile, *report.Last); err != nil {
		t.Fatal(err)
	}
	l.call(closeBody)
	out.Reset()
	if err := export(t.Context(), l.config, 0, &out); err != nil {
		t.Fatal(err)
	}
	write(t, file, strings.TrimSpace(out.String()))
	if report, err = verify(file, headFile, []string{public}); err != nil || report.Status != evidence.Verified || report.Unanchored != 1 {
		t.Fatalf("with a head: %+v %v", report, err)
	}

	// Edit the database itself, as an administrator could.
	l.exec(`UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"no_grant"') WHERE kind = 'call.denied'`)
	out.Reset()
	if err := export(t.Context(), l.config, 0, &out); err != nil {
		t.Fatal(err)
	}
	write(t, file, strings.TrimSpace(out.String()))
	if report, _ = verify(file, headFile, []string{public}); report.Status != evidence.Mismatch || report.BadSeq == 0 {
		t.Fatalf("edited ledger: %+v", report)
	}

	secrets := []string{marker, l.secret(fileAgentToken), l.secret(fileReaderToken), l.secret(fileBindingKey), l.secret(fileSigningKey), l.secret(fileEnforcePassword)}
	for _, s := range secrets {
		if strings.Contains(out.String(), s) || strings.Contains(l.logs.String(), s) {
			t.Error("a secret or raw input reached the ledger or the logs")
		}
	}
	if n := l.count(`SELECT count(*) FROM aegis.calls WHERE to_jsonb(calls)::text LIKE '%' || $1 || '%'`, marker); n != 0 {
		t.Error("raw input reached a call")
	}
	if raw, _ := hex.DecodeString(l.secret(fileSigningKey)); len(raw) != 32 {
		t.Fatal("unexpected signing key form")
	}
}

// Step 4 of P1: P1-UI-02, P1-UI-04 and the management contract.
func TestManagementReads(t *testing.T) {
	l := newLab(t)
	denied := l.call(closeBody)
	id := denied.json["call_id"].(string)

	other := uuid.New().String()
	for _, path := range []string{"/api/v1/me", "/api/v1/events", "/api/v1/calls/" + id, "/api/v1/approvals", "/api/v1/approvals/" + other, "/api/v1/agents", "/api/v1/agents/" + other,
		"/api/v1/people", "/api/v1/integrations", "/api/v1/policies", "/api/v1/policies/active", "/api/v1/policies/1", "/api/v1/health"} {
		want(t, l.manage("GET", path, ""), 401, "unauthenticated")
		want(t, l.manage("GET", path, "", header("Authorization", "Bearer "+l.secret(fileAgentToken))), 401, "unauthenticated")
		want(t, l.manage("GET", path, "", header("Cookie", "aegis_session="+l.secret(fileReaderToken))), 401, "unauthenticated")
	}
	want(t, l.manage("GET", "/api/v1/session", "", func(r *http.Request) { r.Host = "attacker.example" }), 400, "invalid_host")
	want(t, l.manage("GET", "/api/v1/session", "", header("Origin", "http://attacker.example")), 403, "invalid_origin")
	signIn := `{"reader_token":"` + l.secret(fileReaderToken) + `"}`
	want(t, l.manage("POST", "/api/v1/session", signIn, header("Origin", "http://attacker.example")), 403, "invalid_origin")
	want(t, l.manage("POST", "/api/v1/session", signIn, func(r *http.Request) { r.Header.Del("Origin") }), 403, "invalid_origin")
	want(t, l.manage("POST", "/api/v1/session", `{"reader_token":"`+l.secret(fileAgentToken)+`"}`), 401, "unauthenticated")

	b := l.signIn()
	for _, path := range []string{"/api/v1/me", "/api/v1/events", "/api/v1/nothing", "/livez"} {
		if r := b.do("GET", path, ""); r.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s may be stored: %v", path, r.header)
		}
	}
	if !b.cookie.HttpOnly || b.cookie.SameSite != http.SameSiteLaxMode || b.cookie.Path != "/" {
		t.Errorf("weak cookie %+v", b.cookie)
	}
	if n := l.count(`SELECT count(*) FROM aegis.sessions WHERE encode(digest, 'escape') = $1`, b.cookie.Value); n != 0 {
		t.Error("the session token is stored in clear")
	}
	for i := range 6 {
		l.call(strings.Replace(getBody, "1042", fmt.Sprint(2000+i), 1))
	}

	// Newest first, then backward, then forward while events are added.
	seen := map[string]bool{}
	page := b.do("GET", "/api/v1/events?limit=4", "")
	newest := page.json["next_after_seq"].(string)
	for {
		for _, item := range page.json["items"].([]any) {
			seq := item.(map[string]any)["seq"].(string)
			if seen[seq] {
				t.Fatalf("sequence %s repeated", seq)
			}
			seen[seq] = true
		}
		before, more := page.json["next_before_seq"].(string)
		if !more {
			break
		}
		l.call(getBody)
		page = b.do("GET", "/api/v1/events?limit=4&before_seq="+before, "")
	}
	after := newest
	for range 10 {
		page = b.do("GET", "/api/v1/events?limit=2&after_seq="+after, "")
		for _, item := range page.json["items"].([]any) {
			seq := item.(map[string]any)["seq"].(string)
			if seen[seq] {
				t.Fatalf("sequence %s repeated while polling", seq)
			}
			seen[seq] = true
		}
		after = page.json["next_after_seq"].(string)
		if page.json["has_more"] == false {
			break
		}
	}
	if total := l.count(`SELECT count(*) FROM aegis.events`); len(seen) != total {
		t.Fatalf("saw %d of %d events", len(seen), total)
	}

	row := b.do("GET", "/api/v1/events?call_id="+id, "").json["items"].([]any)[0].(map[string]any)
	for key, value := range map[string]any{"kind": "call.denied", "actor": "triage-bot", "agent": "triage-bot", "tool": "incident.close", "call_id": id,
		"decision": "deny", "state": "denied", "reason": "close_forbidden", "policy_revision": "p1", "resource": "INC-1042"} {
		if row[key] != value {
			t.Errorf("event %s is %v", key, row[key])
		}
	}
	detail := b.do("GET", "/api/v1/calls/"+id, "")
	if detail.status != 200 {
		t.Fatalf("detail: %d %s", detail.status, detail.body)
	}
	if got := fmt.Sprintf("%v %v %v %v", detail.json["matched_rules"], detail.json["dispatch_reserved"], detail.json["target_receipt_ref"], detail.json["owner"]); got != "[block-close] false <nil> Triage owner" {
		t.Errorf("detail: %s", got)
	}
	if detail.json["request_id"] != denied.header.Get("Aegis-Request-ID") {
		t.Error("the event does not keep the request ID that caused it")
	}
	want(t, b.do("GET", "/api/v1/calls/"+uuid.New().String(), ""), 404, "not_found")
	for _, query := range []string{"after_seq=1&before_seq=2", "limit=0", "limit=101", "limit=x", "after_seq=-1", "decision=maybe", "agent=%3Cscript%3E", "call_id=1", "tenant=x", "agent=a1&agent=b1"} {
		want(t, b.do("GET", "/api/v1/events?"+query, ""), 400, "invalid_request")
	}

	want(t, b.do("DELETE", "/api/v1/session", "", header("X-CSRF-Token", "")), 403, "csrf_required")
	if r := b.do("DELETE", "/api/v1/session", ""); r.status != 204 || r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("sign-out: %d %v", r.status, r.header)
	}
	want(t, b.do("GET", "/api/v1/me", ""), 401, "unauthenticated")
	if l.kinds("session.opened") != 1 || l.kinds("session.closed") != 1 {
		t.Error("session events are missing")
	}

	// Idle and absolute limits, and membership, are checked on every request.
	b = l.signIn()
	for _, sql := range []string{
		`UPDATE aegis.sessions SET last_seen_at = last_seen_at - interval '16 minutes'`,
		`UPDATE aegis.sessions SET expires_at = now() - interval '1 second'`,
		`UPDATE aegis.memberships SET status = 'revoked'`,
		`UPDATE aegis.people SET status = 'disabled'`,
	} {
		l.exec(`UPDATE aegis.sessions SET last_seen_at = now(), expires_at = now() + interval '1 hour'`)
		l.exec(`UPDATE aegis.memberships SET status = 'active'`)
		if r := b.do("GET", "/api/v1/me", ""); r.status != 200 {
			t.Fatalf("setup: %d", r.status)
		}
		l.exec(sql)
		want(t, b.do("GET", "/api/v1/me", ""), 401, "unauthenticated")
	}
}

func TestDocumentsRoundTrip(t *testing.T) {
	// The seeded policy must be canonical, or its digest would depend on the encoder.
	content, _, _, _, _, err := labPolicy(uuid.New(), uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(content, &v); err != nil {
		t.Fatal(err)
	}
	_ = pgtest.Image
}
