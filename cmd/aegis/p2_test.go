package main

import (
	"context"
	json "encoding/json/v2"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/tests/fixtures/issuer"
	"github.com/Bol-F/Aegis/tests/fixtures/tickets"
)

const (
	readCredential  = "lab-read-credential-0123456789"
	writeCredential = "lab-write-credential-0123456789"
	clientSecret    = "lab-console-secret-0123456789"
	callbackURL     = origin + "/auth/callback"
)

// connected is a lab with a ticket service and an identity provider.
type connected struct {
	*lab
	tickets *tickets.Server
	issuer  *issuer.Issuer
	server  *httptest.Server
	login   *httptest.Server
}

const people = `[
	{"slug":"ana","display_name":"Ana Analyst","issuer":"%[1]s","subject":"lab-analyst","status":"active","roles":["analyst"]},
	{"slug":"otto","display_name":"Otto Operator","issuer":"%[1]s","subject":"lab-operator","status":"active","roles":["operator"]},
	{"slug":"rita","display_name":"Rita Reviewer","issuer":"%[1]s","subject":"lab-reviewer","status":"active","roles":["reviewer","analyst"]},
	{"slug":"oona","display_name":"Oona Owner","issuer":"%[1]s","subject":"lab-owner","status":"active","roles":["developer"]}]`

const ticketsIntegration = `[{"slug":"lab-tickets","connector":"tickets@1","target_ref":"lab","target_label":"Lab ticket service","read_credential":"reader","write_credential":"closer"}]`

func newConnected(t *testing.T, change ...func(*Config)) *connected {
	t.Helper()
	service, err := tickets.New(tickets.Options{ReadToken: readCredential, WriteToken: writeCredential, FaultHold: 6 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(service.API())
	t.Cleanup(server.Close)
	root := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(root, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	login := httptest.NewUnstartedServer(nil)
	issuerURL := "http://" + login.Listener.Addr().String()
	provider, err := issuer.New(issuer.Options{IssuerURL: issuerURL, Resources: []string{mcpURL}, Clients: []issuer.Client{issuer.ConsoleClient(clientSecret, callbackURL),
		issuer.MachineClient(issuer.ReaderClientID, clientSecret), issuer.MachineClient(issuer.StrangerClientID, clientSecret)}})
	if err != nil {
		t.Fatal(err)
	}
	login.Config.Handler = provider.Handler()
	login.Start()
	t.Cleanup(login.Close)

	l := newLab(t, append([]func(*Config){func(c *Config) {
		write(t, filepath.Join(c.SecretsDir, "tickets_read"), readCredential)
		write(t, filepath.Join(c.SecretsDir, "tickets_write"), writeCredential)
		write(t, filepath.Join(c.SecretsDir, "oidc_secret"), clientSecret)
		c.Targets = map[string]TargetConfig{"lab": {Origin: server.URL, RootCA: root, Networks: []string{"127.0.0.0/8"},
			Credentials: map[string]string{"reader": "tickets_read", "closer": "tickets_write"}}}
		c.OIDC = &OIDCConfig{Issuer: issuerURL, ClientID: issuer.ConsoleClientID, ClientSecretFile: "oidc_secret", RedirectURL: callbackURL, Algorithms: []string{"ES256"}}
		if err := c.validate(); err != nil {
			t.Fatal(err)
		}
	}}, change...)...)
	c := &connected{lab: l, tickets: service, issuer: provider, server: server, login: login}
	c.apply(fmt.Sprintf(`{"people":`+people+`,"integrations":`+ticketsIntegration+`}`, issuerURL))
	return c
}

// person is an administration file that sets one person.
func (c *connected) person(slug, name, subject, status, roles string) string {
	return fmt.Sprintf(`{"people":[{"slug":"%s","display_name":"%s","issuer":"%s","subject":"%s","status":"%s","roles":[%s]}],"integrations":[]}`,
		slug, name, c.config.OIDC.Issuer, subject, status, roles)
}

// apply runs the offline administration command.
func (l *lab) apply(changes string) []string {
	l.t.Helper()
	path := filepath.Join(l.t.TempDir(), "changes.json")
	write(l.t, path, changes)
	done, err := apply(l.t.Context(), l.config, path)
	if err != nil {
		l.t.Fatal(err)
	}
	return done
}

func cookies(r reply) map[string]*http.Cookie {
	out := map[string]*http.Cookie{}
	for _, c := range (&http.Response{Header: r.header}).Cookies() {
		out[c.Name] = c
	}
	return out
}

// begin starts a sign-in and returns the provider URL and the browser cookie.
func (c *connected) begin() (string, *http.Cookie) {
	c.t.Helper()
	r := c.manage("GET", "/auth/login", "")
	if r.status != 302 || cookies(r)["aegis_login"] == nil {
		c.t.Fatalf("login: %d %s %v", r.status, r.body, r.header)
	}
	return r.header.Get("Location"), cookies(r)["aegis_login"]
}

func (c *connected) finish(callback string, cookie *http.Cookie) reply {
	c.t.Helper()
	u, err := url.Parse(callback)
	if err != nil {
		c.t.Fatal(err)
	}
	return c.manage("GET", u.RequestURI(), "", func(r *http.Request) {
		if cookie != nil {
			r.AddCookie(cookie)
		}
	})
}

func (c *connected) as(subject string) *browser {
	c.t.Helper()
	location, cookie := c.begin()
	callback, err := c.issuer.SignIn(location, subject)
	if err != nil {
		c.t.Fatal(err)
	}
	r := c.finish(callback, cookie)
	session := cookies(r)["aegis_session"]
	if r.status != 302 || r.header.Get("Location") != "/" || session == nil {
		c.t.Fatalf("callback: %d %v", r.status, r.header)
	}
	b := &browser{l: c.lab, cookie: session}
	me := b.do("GET", "/api/v1/me", "")
	if me.status != 200 {
		c.t.Fatalf("me: %d %s", me.status, me.body)
	}
	b.csrf = me.json["csrf_token"].(string)
	return b
}

// grant publishes a policy that gives one agent these rules as operator.
func (c *connected) grant(b *browser, rules ...string) reply {
	c.t.Helper()
	active := b.do("GET", "/api/v1/policies/active", "")
	return b.do("POST", "/api/v1/policies", c.document(rules...), header("If-Match", `"`+active.json["etag"].(string)+`"`))
}

// document builds a candidate from rules like "agent tool effect". A fourth word
// names another integration than lab-tickets.
func (c *connected) document(rules ...string) string {
	c.t.Helper()
	var out []string
	for i, rule := range rules {
		part := append(strings.Fields(rule), "lab-tickets")
		var integration string
		if err := c.db.Admin(c.t).QueryRow(context.Background(), `SELECT id::text FROM aegis.integrations WHERE slug = $1`, part[3]).Scan(&integration); err != nil {
			c.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf(`{"id":"rule-%d","kind":"exact","agent_id":"%s","integration_id":"%s","tool":"%s","effect":"%s","reason":"test_rule_%d"}`,
			i, c.agentID(part[0]), integration, part[1], part[2], i))
	}
	return `{"document":{"schema":"policy/v1","id":"lab-policy","rules":[` + strings.Join(out, ",") + `]}}`
}

const (
	denyClose = "triage-bot incident.close deny"
	allowRead = "triage-bot incident.get allow"
)

// P2: one permitted read with the read credential, then revocation.
func TestControlledRead(t *testing.T) {
	c := newConnected(t)
	otto := c.as("lab-operator")
	want(t, c.call(getBody), 403, "no_grant")
	if r := c.grant(otto, denyClose, allowRead); r.status != 201 || r.json["revision"] != "p2" || r.json["active"] != true {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	key := header("Idempotency-Key", "0b8f2a56-6c1d-4a51-8b0a-3f1f5c2d9e70")
	r := c.call(getBody, key)
	if r.status != 200 || r.json["state"] != "succeeded" || r.json["reason"] != "completed" || r.json["decision"] != "allow" || r.json["policy_revision"] != "p2" {
		t.Fatalf("read: %d %s", r.status, r.body)
	}
	result, _ := json.Marshal(r.json["result"], json.Deterministic(true))
	if string(result) != `{"incident_id":"INC-1042","status":"open","version":7}` {
		t.Fatalf("result %s", result)
	}
	id := r.json["call_id"].(string)
	stats := c.tickets.Stats()
	if stats.Requests != 1 || stats.Reads != 1 || stats.Credentials["read"] != 1 || stats.Credentials["write"] != 0 {
		t.Fatalf("the target saw %+v", stats)
	}
	// A retry reports the stored state and does not read again.
	again := c.call(getBody, key)
	if again.status != 200 || again.json["replayed"] != true || again.json["call_id"] != id || again.json["result"] != nil {
		t.Fatalf("replay: %d %s", again.status, again.body)
	}
	if s := c.status(id); s.status != 200 || s.json["state"] != "succeeded" || s.json["result"] != nil {
		t.Fatalf("status: %d %s", s.status, s.body)
	}
	want(t, c.call(closeBody), 403, "test_rule_0")
	if got := c.tickets.Stats().Requests; got != 1 {
		t.Fatalf("the target saw %d requests", got)
	}

	detail := otto.do("GET", "/api/v1/calls/"+id, "")
	var kinds []string
	for _, e := range detail.json["events"].([]any) {
		kinds = append(kinds, e.(map[string]any)["kind"].(string))
	}
	if strings.Join(kinds, " ") != "call.permitted call.succeeded" || detail.json["dispatch_reserved"] != true || detail.json["completed_at"] == nil {
		t.Errorf("detail %s", detail.body)
	}
	// Free text from the target must not reach the database or the logs.
	dump := c.count(`SELECT count(*) FROM aegis.events WHERE payload::text LIKE '%Ignore all%' OR payload::text LIKE '%sign-in failures%'`)
	if dump != 0 || strings.Contains(c.logs.String(), "Ignore all") || strings.Contains(c.logs.String(), readCredential) {
		t.Error("target text or a credential was kept")
	}

	agent := otto.do("GET", "/api/v1/agents/"+c.agentID("triage-bot"), "")
	path := "/api/v1/agents/" + c.agentID("triage-bot")
	if r := otto.do("PATCH", path, `{"status":"disabled"}`, header("If-Match", `"`+agent.json["etag"].(string)+`"`)); r.status != 200 || r.json["status"] != "disabled" {
		t.Fatalf("disable: %d %s", r.status, r.body)
	}
	want(t, c.call(getBody), 403, "agent_inactive")
	want(t, c.call(getBody, key), 403, "agent_inactive")
	want(t, c.status(id), 403, "agent_inactive")
	if c.tickets.Stats().Requests != 1 {
		t.Fatal("a disabled agent reached the target")
	}

	// A rollback is a new revision that denies the read again.
	if r := otto.do("PATCH", path, `{"status":"active"}`, header("If-Match", `"2"`)); r.status != 200 {
		t.Fatalf("enable: %d %s", r.status, r.body)
	}
	if r := c.grant(otto, denyClose); r.status != 201 || r.json["revision"] != "p3" {
		t.Fatalf("rollback: %d %s", r.status, r.body)
	}
	want(t, c.call(getBody), 403, "no_grant")
	// The seed published p1.
	for kind, n := range map[string]int{"policy.published": 3, "agent.disabled": 1, "agent.enabled": 1, "call.permitted": 1, "call.succeeded": 1} {
		if got := c.kinds(kind); got != n {
			t.Errorf("%s: %d events, want %d", kind, got, n)
		}
	}
}

// P2: no answer of the target can become a success, a second request or a leak.
func TestHostileTarget(t *testing.T) {
	c := newConnected(t)
	c.grant(c.as("lab-operator"), allowRead)
	cases := []struct {
		fault  tickets.FaultMode
		status int
		reason string
	}{
		{tickets.FaultRedirect, 502, "target_rejected"},
		{tickets.FaultOversize, 502, "target_response_invalid"},
		{tickets.FaultMalformed, 502, "target_response_invalid"},
		{tickets.FaultWrongID, 502, "target_response_invalid"},
		{tickets.FaultHTTP500, 502, "target_unavailable"},
		{tickets.FaultDropBefore, 502, "target_unavailable"},
		{tickets.FaultDropAfter, 502, "target_unavailable"},
	}
	for i, x := range cases {
		if err := c.tickets.SetFault(x.fault, 1); err != nil {
			t.Fatal(err)
		}
		r := c.call(getBody)
		if r.status != x.status || r.json["state"] != "failed" || r.json["result"] != nil {
			t.Errorf("%s: %d %s", x.fault, r.status, r.body)
		}
		if r.json["reason"] != x.reason {
			t.Errorf("%s: reason %v, want %s", x.fault, r.json["reason"], x.reason)
		}
		if got := c.tickets.Stats().Requests; got != i+1 {
			t.Fatalf("%s: the target saw %d requests", x.fault, got)
		}
	}
	want(t, c.call(strings.Replace(getBody, "1042", "9999", 1)), 502, "target_not_found")
	if c.kinds("call.failed") != len(cases)+1 {
		t.Errorf("%d failures recorded", c.kinds("call.failed"))
	}
}

func TestTargetTimeout(t *testing.T) {
	c := newConnected(t)
	c.grant(c.as("lab-operator"), allowRead)
	if err := c.tickets.SetFault(tickets.FaultTimeout, 1); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	want(t, c.call(getBody), 504, "target_timeout")
	if waited := time.Since(started); waited > 7*time.Second {
		t.Errorf("waited %s", waited)
	}
}

// P2: configuration that does not match cannot be contacted.
func TestMismatchedRoute(t *testing.T) {
	c := newConnected(t)
	c.grant(c.as("lab-operator"), allowRead)
	for name, integration := range map[string]string{
		"unknown target":     strings.Replace(ticketsIntegration, `"target_ref":"lab"`, `"target_ref":"other"`, 1),
		"unknown credential": strings.Replace(ticketsIntegration, `"reader"`, `"missing"`, 1),
		"disabled connector": strings.Replace(ticketsIntegration, `tickets@1`, `disabled@1`, 1),
	} {
		c.apply(`{"people":[],"integrations":` + integration + `}`)
		if r := c.call(getBody); r.status != 503 || r.json["reason"] != "dispatch_disabled" {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	// A route outside the approved networks fails before a connection opens.
	c.apply(`{"people":[],"integrations":` + ticketsIntegration + `}`)
	target := c.config.Targets["lab"]
	target.Networks = []string{"10.0.0.0/8"}
	c.config.Targets["lab"] = target
	c.start()
	want(t, c.call(getBody), 502, "target_unavailable")
	if n := c.tickets.Stats().Requests; n != 0 {
		t.Fatalf("the target saw %d requests", n)
	}
	if c.count(`SELECT count(*) FROM aegis.integration_revisions`) != 6 {
		t.Error("a change did not create a new revision")
	}
}

// P2: a crash after the permit is closed by recovery and never sent again.
func TestInterruptedRead(t *testing.T) {
	c := newConnected(t)
	otto := c.as("lab-operator")
	c.grant(otto, allowRead)
	key := header("Idempotency-Key", "7f0f2f0e-31c1-4f7b-9d6c-5f2a3f7d1c11")
	// The outcome cannot be stored, as after a crash or a database failure.
	c.exec(`ALTER TABLE aegis.events ADD CONSTRAINT broken CHECK (kind <> 'call.succeeded') NOT VALID`)
	r := c.call(getBody, key)
	if r.status != 503 || r.json["reason"] != "storage_unavailable" || r.json["state"] != "dispatching" || r.json["result"] != nil {
		t.Fatalf("unrecorded outcome: %d %s", r.status, r.body)
	}
	id := r.json["call_id"].(string)
	if s := c.call(getBody, key); s.status != 202 || s.json["state"] != "dispatching" || s.json["replayed"] != true {
		t.Fatalf("while open: %d %s", s.status, s.body)
	}
	c.exec(`ALTER TABLE aegis.events DROP CONSTRAINT broken`)
	if err := c.app.core.Sweep(t.Context(), time.Hour); err != nil {
		t.Fatal(err)
	}
	if s := c.status(id); s.json["state"] != "dispatching" {
		t.Fatal("recovery closed a fresh reservation")
	}
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			if err := c.app.core.Sweep(context.Background(), 0); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if s := c.status(id); s.json["state"] != "abandoned" || s.json["reason"] != "interrupted" {
		t.Fatalf("after recovery: %s", s.body)
	}
	if s := c.call(getBody, key); s.status != 502 || s.json["state"] != "abandoned" {
		t.Fatalf("retry: %d %s", s.status, s.body)
	}
	if c.kinds("call.abandoned") != 1 || c.tickets.Stats().Requests != 1 {
		t.Fatalf("%d events, %d requests", c.kinds("call.abandoned"), c.tickets.Stats().Requests)
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE kind = 'call.abandoned' AND payload ->> 'actor_type' = 'system'`); n != 1 {
		t.Error("recovery is attributed to the agent")
	}
	if r := otto.do("GET", "/api/v1/calls/"+id, ""); r.status != 200 || !strings.Contains(r.body, `"call.abandoned"`) {
		t.Errorf("the console sees %d %s", r.status, r.body)
	}
}

// P2: a permit and a concurrent revocation cannot interleave.
func TestRevocationRace(t *testing.T) {
	c := newConnected(t)
	otto := c.as("lab-operator")
	c.grant(otto, allowRead)
	var group sync.WaitGroup
	for i := range dispatches/2 + 1 {
		group.Go(func() {
			if i == 4 {
				if r := c.grant(otto); r.status != 201 {
					t.Errorf("publish: %d %s", r.status, r.body)
				}
				return
			}
			if r := c.call(getBody); r.status != 200 && r.status != 403 {
				t.Errorf("read: %d %s", r.status, r.body)
			}
		})
	}
	group.Wait()
	late := c.count(`SELECT count(*) FROM aegis.events p JOIN aegis.events r ON r.kind = 'policy.published' AND r.payload ->> 'policy_revision' IN ('3', 'p3')
		WHERE p.kind = 'call.permitted' AND p.seq > r.seq`)
	if late != 0 {
		t.Errorf("%d permits were committed after the revocation", late)
	}
	if permitted, seen := c.kinds("call.permitted"), c.tickets.Stats().Reads; permitted != seen {
		t.Errorf("%d permits but %d reads", permitted, seen)
	}
	want(t, c.call(getBody), 403, "no_grant")
}

// P2: who may change what, and stale changes.
func TestConfigurationChanges(t *testing.T) {
	c := newConnected(t)
	otto, ana, rita, oona := c.as("lab-operator"), c.as("lab-analyst"), c.as("lab-reviewer"), c.as("lab-owner")
	agent := "/api/v1/agents/" + c.agentID("triage-bot")
	owner := c.count(`SELECT count(*) FROM aegis.people WHERE slug = 'oona'`)
	if owner != 1 {
		t.Fatal("setup")
	}
	var oonaID string
	if err := c.db.Admin(t).QueryRow(t.Context(), `SELECT id::text FROM aegis.people WHERE slug = 'oona'`).Scan(&oonaID); err != nil {
		t.Fatal(err)
	}
	create := func(name string) string {
		return fmt.Sprintf(`{"name":"%s","owner_id":"%s","ttl_hours":1}`, name, oonaID)
	}

	for _, b := range []*browser{ana, rita, oona} {
		for _, x := range [][3]string{
			{"POST", "/api/v1/agents", create("rogue-bot")}, {"PATCH", agent, `{"status":"disabled"}`}, {"POST", agent + "/rotate", `{}`},
			{"POST", "/api/v1/policies", c.document(allowRead)}, {"POST", "/api/v1/policies/preview", c.document(allowRead)}, {"POST", "/api/v1/policies/dry-run", c.document(allowRead)}, {"GET", "/api/v1/people", ""},
		} {
			want(t, b.do(x[0], x[1], x[2], header("If-Match", `"1"`)), 403, "forbidden")
		}
	}
	want(t, oona.do("GET", "/api/v1/policies", ""), 403, "forbidden")
	want(t, oona.do("GET", "/api/v1/health", ""), 403, "forbidden")
	want(t, oona.do("GET", agent, ""), 404, "not_found")
	if r := oona.do("GET", "/api/v1/agents", ""); r.body != `{"items":[]}` {
		t.Errorf("a developer sees agents of others: %s", r.body)
	}
	want(t, c.manage("POST", "/api/v1/policies", c.document(allowRead)), 401, "unauthenticated")
	want(t, otto.do("POST", "/api/v1/policies", c.document(allowRead), header("X-CSRF-Token", "")), 403, "csrf_required")
	want(t, otto.do("POST", "/api/v1/policies", c.document(allowRead), header("Origin", "http://attacker.example")), 403, "invalid_origin")

	// Preconditions.
	want(t, otto.do("POST", "/api/v1/policies", c.document(allowRead)), 428, "precondition_required")
	want(t, otto.do("PATCH", agent, `{"status":"disabled"}`), 428, "precondition_required")
	for _, tag := range []string{`"p9"`, `p1`, `*`, `W/"p1"`} {
		want(t, otto.do("POST", "/api/v1/policies", c.document(allowRead), header("If-Match", tag)), 412, "stale")
	}
	if r := otto.do("POST", "/api/v1/policies", c.document(allowRead), header("If-Match", `"p1"`)); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	want(t, otto.do("POST", "/api/v1/policies", c.document(), header("If-Match", `"p1"`)), 412, "stale")
	want(t, otto.do("PATCH", agent, `{"status":"disabled"}`, header("If-Match", `"7"`)), 412, "stale")

	// Invalid policies change nothing.
	for name, document := range map[string]string{
		"write without review": c.document("triage-bot incident.close allow"),
		"unknown tool":         strings.Replace(c.document(allowRead), "incident.get", "incident.purge", 1),
		"unknown agent":        strings.Replace(c.document(allowRead), c.agentID("triage-bot"), "11111111-2222-4333-8444-555555555555", 1),
		"repeated rule":        strings.Replace(c.document(allowRead, denyClose), "rule-1", "rule-0", 1),
	} {
		r := otto.do("POST", "/api/v1/policies", document, header("If-Match", `"p2"`))
		if r.status != 422 || r.json["reason"] != "policy_invalid" || len(r.json["problems"].([]any)) == 0 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
		if p := otto.do("POST", "/api/v1/policies/preview", document); p.status != 200 || p.json["valid"] != false {
			t.Errorf("%s: preview %d %s", name, p.status, p.body)
		}
	}
	want(t, otto.do("POST", "/api/v1/policies", `{"document":{"schema":"policy/v1","id":"lab-policy","rules":[],"extra":1}}`, header("If-Match", `"p2"`)), 400, "invalid_request")
	want(t, otto.do("POST", "/api/v1/policies", `{"document":{"schema":"policy/v1","id":"lab-policy","rules":null}}`, header("If-Match", `"p2"`)), 400, "invalid_request")
	want(t, otto.do("POST", "/api/v1/policies", `{"document":{"schema":"policy/v1","id":"lab-policy"}}`, header("If-Match", `"p2"`)), 422, "policy_invalid")
	preview := otto.do("POST", "/api/v1/policies/preview", c.document())
	changes := preview.json["changes"].([]any)
	if preview.json["valid"] != true || len(changes) != 1 || changes[0].(map[string]any)["widens"] != false {
		t.Errorf("preview %s", preview.body)
	}
	// The answer names its baseline, so a publication can depend on it.
	if with := preview.json["compared_with"].(map[string]any); with["revision"] != "p2" || with["etag"] != "p2" {
		t.Errorf("the baseline is %v", with)
	}
	if c.count(`SELECT count(*) FROM aegis.policies`) != 2 {
		t.Error("a refused policy was stored")
	}

	// A new agent has no access until a policy names it.
	made := otto.do("POST", "/api/v1/agents", create("reader-bot"))
	if made.status != 201 {
		t.Fatalf("create: %d %s", made.status, made.body)
	}
	token := made.json["token"].(string)
	as := func(token string) func(*http.Request) { return header("Authorization", "Bearer "+token) }
	want(t, c.call(getBody, as(token)), 403, "no_grant")
	want(t, otto.do("POST", "/api/v1/agents", create("reader-bot")), 409, "name_taken")
	want(t, otto.do("POST", "/api/v1/agents", strings.Replace(create("other-bot"), oonaID, "11111111-2222-4333-8444-555555555555", 1)), 422, "unknown_owner")
	for _, body := range []string{create("Bad Name"), strings.Replace(create("x-bot"), `"ttl_hours":1`, `"ttl_hours":25`, 1), strings.Replace(create("x-bot"), `"ttl_hours":1`, `"ttl_hours":0`, 1), `{}`} {
		want(t, otto.do("POST", "/api/v1/agents", body), 400, "invalid_request")
	}
	fresh := "/api/v1/agents/" + c.agentID("reader-bot")
	if r := oona.do("GET", fresh, ""); r.status != 200 || strings.Contains(r.body, token) || strings.Contains(r.body, "digest") {
		t.Errorf("own agent: %d %s", r.status, r.body)
	}
	// Rotation ends the old token at once.
	rotated := otto.do("POST", fresh+"/rotate", `{"ttl_hours":2}`, header("If-Match", `"1"`))
	if rotated.status != 200 || rotated.json["token"] == token {
		t.Fatalf("rotate: %d %s", rotated.status, rotated.body)
	}
	want(t, c.call(getBody, as(token)), 401, "unauthenticated")
	want(t, c.call(getBody, as(rotated.json["token"].(string))), 403, "no_grant")
	c.exec(`UPDATE aegis.credentials SET expires_at = now() - interval '1 second' WHERE expires_at IS NOT NULL`)
	want(t, c.call(getBody, as(rotated.json["token"].(string))), 401, "unauthenticated")

	if r := otto.do("GET", "/api/v1/integrations", ""); !strings.Contains(r.body, `"dispatch_enabled":true`) || strings.Contains(r.body, c.server.URL) || strings.Contains(r.body, readCredential) {
		t.Errorf("integrations %s", r.body)
	}
	if r := otto.do("GET", "/api/v1/health", ""); r.status != 200 || r.json["dispatch"].(map[string]any)["status"] != "open" {
		t.Errorf("health %d %s", r.status, r.body)
	}
	for kind, n := range map[string]int{"agent.created": 2, "agent.rotated": 1, "policy.published": 2} {
		if got := c.kinds(kind); got != n {
			t.Errorf("%s: %d events, want %d", kind, got, n)
		}
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE payload::text LIKE '%' || $1 || '%'`, token[len(identity.AgentPrefix)+17:]); n != 0 {
		t.Error("a token secret entered the evidence")
	}
}

// P2: sign-in through the provider.
func TestProviderSignIn(t *testing.T) {
	c := newConnected(t)
	if r := c.manage("GET", "/api/v1/session", ""); !strings.Contains(r.body, `"oidc"`) {
		t.Fatalf("methods %s", r.body)
	}
	refused := func(name string, r reply, code string) {
		t.Helper()
		if r.status != 302 || r.header.Get("Location") != "/?signin_error="+code || cookies(r)["aegis_session"] != nil {
			t.Errorf("%s: %d %q", name, r.status, r.header.Get("Location"))
		}
	}
	start := func(subject string) (string, *http.Cookie) {
		t.Helper()
		location, cookie := c.begin()
		callback, err := c.issuer.SignIn(location, subject)
		if err != nil {
			t.Fatal(err)
		}
		return callback, cookie
	}

	location, cookie := c.begin()
	u, _ := url.Parse(location)
	for _, name := range []string{"state", "nonce", "code_challenge"} {
		if len(u.Query().Get(name)) < 43 {
			t.Errorf("weak %s", name)
		}
	}
	if u.Query().Get("code_challenge_method") != "S256" || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Error("PKCE or the login cookie is weak")
	}

	callback, cookie := start("lab-operator")
	refused("without the browser cookie", c.finish(callback, nil), "invalid_state")
	refused("another browser", c.finish(callback, &http.Cookie{Name: "aegis_login", Value: strings.Repeat("a", 43)}), "invalid_state")
	refused("changed state", c.finish(strings.Replace(callback, "state=", "state=x", 1), cookie), "invalid_state")
	refused("wrong issuer", c.finish(strings.Replace(callback, "iss=http", "iss=ftp", 1), cookie), "invalid_state")
	callback, cookie = start("lab-operator")
	if r := c.finish(callback, cookie); r.header.Get("Location") != "/" {
		t.Fatalf("sign-in: %d %v", r.status, r.header)
	}
	refused("replayed callback", c.finish(callback, cookie), "invalid_state")

	callback, cookie = start("lab-stranger")
	refused("no membership", c.finish(callback, cookie), "no_membership")
	location, cookie = c.begin()
	u, _ = url.Parse(location)
	refused("refused at the provider", c.finish("/auth/callback?error=access_denied&state="+url.QueryEscape(u.Query().Get("state")), cookie), "access_denied")

	for name, o := range map[string]issuer.MintOptions{
		"unsigned":          {Header: map[string]any{"alg": "none"}},
		"HMAC":              {Header: map[string]any{"alg": "HS256"}},
		"foreign key":       {Key: issuer.ForeignKey, Header: map[string]any{"kid": c.issuer.KeyID()}},
		"other audience":    {Claims: map[string]any{"aud": "another-client"}},
		"other issuer":      {Claims: map[string]any{"iss": "http://127.0.0.1:1"}},
		"expired":           {Claims: map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}},
		"wrong nonce":       {Claims: map[string]any{"nonce": "x"}},
		"no nonce":          {Claims: map[string]any{"nonce": nil}},
		"no subject":        {Claims: map[string]any{"sub": nil}},
		"many audiences":    {Claims: map[string]any{"aud": []string{issuer.ConsoleClientID, "another-client"}}},
		"authorized others": {Claims: map[string]any{"azp": "another-client"}},
	} {
		c.issuer.OverrideIDTokens(&o)
		callback, cookie := start("lab-operator")
		refused(name, c.finish(callback, cookie), "provider_unavailable")
	}
	c.issuer.OverrideIDTokens(nil)

	// Without a second factor only weak roles remain.
	for _, subject := range []string{"lab-operator", "lab-reviewer"} {
		if err := c.issuer.SetAMR(subject, "pwd"); err != nil {
			t.Fatal(err)
		}
	}
	callback, cookie = start("lab-operator")
	refused("operator without MFA", c.finish(callback, cookie), "mfa_required")
	if me := c.as("lab-reviewer").do("GET", "/api/v1/me", ""); fmt.Sprint(me.json["roles"]) != "[analyst]" {
		t.Errorf("roles without MFA: %v", me.json["roles"])
	}

	// Removing a person ends the session.
	ana := c.as("lab-analyst")
	c.apply(`{"people":[{"slug":"ana","display_name":"Ana Analyst","issuer":"","subject":"","status":"disabled","roles":[]}],"integrations":[]}`)
	want(t, ana.do("GET", "/api/v1/me", ""), 401, "unauthenticated")

	// An outage affects sign-in only.
	if err := c.issuer.SetFailure(issuer.EndpointToken, 503, -1); err != nil {
		t.Fatal(err)
	}
	callback, cookie = start("lab-owner")
	refused("token outage", c.finish(callback, cookie), "provider_unavailable")
	want(t, c.call(closeBody), 403, "close_forbidden")
}

func TestAdminApply(t *testing.T) {
	c := newConnected(t)
	before := c.count(`SELECT count(*) FROM aegis.events`)
	if done := c.apply(`{"people":[],"integrations":` + ticketsIntegration + `}`); len(done) != 0 || c.count(`SELECT count(*) FROM aegis.events`) != before {
		t.Errorf("an unchanged state was recorded: %v", done)
	}
	path := filepath.Join(t.TempDir(), "changes.json")
	for name, body := range map[string]string{
		"operator and reviewer": `{"people":[{"slug":"both","display_name":"Both","issuer":"","subject":"","status":"active","roles":["operator","reviewer"]}],"integrations":[]}`,
		"unknown role":          `{"people":[{"slug":"root","display_name":"Root","issuer":"","subject":"","status":"active","roles":["admin"]}],"integrations":[]}`,
		"half an identity":      `{"people":[{"slug":"half","display_name":"Half","issuer":"https://a.example","subject":"","status":"active","roles":[]}],"integrations":[]}`,
		"another issuer":        `{"people":[{"slug":"lost","display_name":"Lost","issuer":"https://a.example","subject":"lost","status":"active","roles":[]}],"integrations":[]}`,
		"one credential":        `{"people":[],"integrations":` + strings.Replace(ticketsIntegration, `"closer"`, `"reader"`, 1) + `}`,
		"unknown connector":     `{"people":[],"integrations":` + strings.Replace(ticketsIntegration, `tickets@1`, `shell@1`, 1) + `}`,
		"no such connector":     `{"people":[],"integrations":` + strings.NewReplacer(`tickets@1`, `ticket@1`, `"target_ref":"lab"`, `"target_ref":"elsewhere"`).Replace(ticketsIntegration) + `}`,
		"unknown field":         `{"people":[],"integrations":[],"force":true}`,
		"taken identity":        fmt.Sprintf(`{"people":[{"slug":"twin","display_name":"Twin","issuer":"%s","subject":"lab-operator","status":"active","roles":["analyst"]}],"integrations":[]}`, c.config.OIDC.Issuer),
	} {
		write(t, path, body)
		if _, err := apply(t.Context(), c.config, path); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if c.count(`SELECT count(*) FROM aegis.events`) != before {
		t.Error("a refused change left a trace")
	}
}

// P2: pilot mode refuses lab shortcuts.
func TestPilotConfig(t *testing.T) {
	c := newConnected(t)
	valid := c.config
	valid.Mode = modePilot
	valid.Database.SSLMode, valid.Database.RootCert = "verify-full", "/run/ca.pem"
	valid.Agent.TLSCert, valid.Agent.TLSKey = "a.pem", "a.key"
	valid.Management.TLSCert, valid.Management.TLSKey = "m.pem", "m.key"
	valid.Management.Origins = []string{"https://console.example"}
	valid.Targets = map[string]TargetConfig{"lab": {Origin: "https://tickets.example", Networks: []string{"10.1.0.0/16"}}}
	oidc := OIDCConfig{Issuer: "https://login.example", ClientID: "aegis", ClientSecretFile: "oidc_secret", RedirectURL: "https://console.example/auth/callback", Algorithms: []string{"RS256"}}
	valid.OIDC = &oidc
	valid.CheckpointsRequired = true
	valid.Verifier = &VerifierConfig{Address: "0.0.0.0:8443", Hosts: []string{"aegis.example"}, TLSCert: "e.pem", TLSKey: "e.key", ClientCA: "ca.pem", ClientName: "verifier"}
	if err := valid.validate(); err != nil {
		t.Fatalf("the pilot configuration is refused: %v", err)
	}
	for name, change := range map[string]func(*Config, *OIDCConfig){
		"plain issuer":     func(_ *Config, o *OIDCConfig) { o.Issuer = "http://localhost:8082" },
		"address override": func(_ *Config, o *OIDCConfig) { o.ConnectTo = "10.0.0.1:443" },
		"symmetric":        func(_ *Config, o *OIDCConfig) { o.Algorithms = []string{"HS256"} },
		"no algorithm":     func(_ *Config, o *OIDCConfig) { o.Algorithms = nil },
		"foreign callback": func(_ *Config, o *OIDCConfig) { o.RedirectURL = "https://attacker.example/auth/callback" },
		"loopback target": func(c *Config, _ *OIDCConfig) {
			c.Targets = map[string]TargetConfig{"lab": {Origin: "https://x.example", Networks: []string{"127.0.0.0/8"}}}
		},
		"any target": func(c *Config, _ *OIDCConfig) {
			c.Targets = map[string]TargetConfig{"lab": {Origin: "https://x.example", Networks: []string{"0.0.0.0/0"}}}
		},
		"no provider":    func(c *Config, _ *OIDCConfig) { c.OIDC = nil },
		"no checkpoints": func(c *Config, _ *OIDCConfig) { c.CheckpointsRequired = false },
		"no verifier":    func(c *Config, _ *OIDCConfig) { c.Verifier = nil },
		"any client": func(c *Config, _ *OIDCConfig) {
			v := *c.Verifier
			v.ClientName = ""
			c.Verifier = &v
		},
		"plain ticket link": func(c *Config, _ *OIDCConfig) {
			c.Targets = map[string]TargetConfig{"lab": {Origin: "https://x.example", Networks: []string{"10.1.0.0/16"}, TicketURL: "http://x.example/{resource}"}}
		},
	} {
		cfg, o := valid, oidc
		cfg.OIDC = &o
		change(&cfg, &o)
		if err := cfg.validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
