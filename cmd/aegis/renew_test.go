package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
)

// renew asks for a new token with the lab agent's token or with another one.
func (l *lab) renew(change ...func(*http.Request)) reply {
	l.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://"+agentHost+"/v1/token", nil)
	r.Header.Set("Authorization", "Bearer "+l.secret(fileAgentToken))
	for _, f := range change {
		f(r)
	}
	rec := httptest.NewRecorder()
	l.app.agent.ServeHTTP(rec, r)
	out := read(rec)
	l.conforms(agentContract, r.Method, r.URL.Path, "", out)
	return out
}

func bearer(token string) func(*http.Request) { return header("Authorization", "Bearer "+token) }

// issue rotates the lab agent's token as an operator and lets the agent use the
// new one.
func (c *reviewed) issue(body string) string {
	c.t.Helper()
	path := "/api/v1/agents/" + c.agentID("triage-bot")
	tag := c.otto.do("GET", path, "").json["etag"].(string)
	r := c.otto.do("POST", path+"/rotate", body, header("If-Match", `"`+tag+`"`))
	if r.status != 200 {
		c.t.Fatalf("rotate: %d %s", r.status, r.body)
	}
	return c.takes(r)
}

// takes lets the lab agent use the token of an answer.
func (l *lab) takes(r reply) string {
	l.t.Helper()
	token, ok := r.json["token"].(string)
	if r.status != 200 || !ok {
		l.t.Fatalf("no token: %d %s", r.status, r.body)
	}
	write(l.t, l.config.SecretsDir+"/"+fileAgentToken, token)
	return token
}

// ages lets time go by for every agent token.
func (l *lab) ages(d time.Duration) {
	l.t.Helper()
	l.rewrite(`UPDATE aegis.agents SET standing_since = standing_since - $1::interval`, d)
	l.rewrite(`UPDATE aegis.credentials SET created_at = created_at - $1::interval, expires_at = expires_at - $1::interval,
		renewable_until = renewable_until - $1::interval, revoked_at = revoked_at - $1::interval WHERE principal_type = 'agent'`, d)
}

func ends(t *testing.T, r reply, name string) time.Time {
	t.Helper()
	text, _ := r.json[name].(string)
	when, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatalf("%s: %v in %s", name, err, r.body)
	}
	return when
}

func near(t *testing.T, what string, got time.Time, want time.Duration) {
	t.Helper()
	if d := time.Until(got) - want; d > time.Second || d < -2*time.Minute {
		t.Errorf("%s ends in %v, want %v", what, time.Until(got), want)
	}
}

// M4: an agent works for three days and more without an operator, and its token
// never lives for longer than a day. At the end that the operator set, it stops.
func TestThreeDaysWithoutAnOperator(t *testing.T) {
	c := newReviewed(t)
	c.issue(`{"ttl_hours":24,"renewable_days":4}`)
	rotated, renewed := c.kinds("agent.rotated"), 0
	const step = 16 * time.Hour
	for passed := step; passed < 4*24*time.Hour; passed += step {
		c.ages(step)
		r := c.renew()
		c.takes(r)
		renewed++
		near(t, "the token", ends(t, r, "expires_at"), min(24*time.Hour, 4*24*time.Hour-passed))
		near(t, "the chain", ends(t, r, "renewable_until"), 4*24*time.Hour-passed)
		want(t, c.call(getBody), 200, "completed")
	}
	if renewed != 5 || c.kinds("agent.renewed") != renewed || c.kinds("agent.rotated") != rotated {
		t.Errorf("%d renewals, %d recorded, %d rotations", renewed, c.kinds("agent.renewed"), c.kinds("agent.rotated")-rotated)
	}
	c.ages(step)
	want(t, c.renew(), 401, "unauthenticated")
	want(t, c.call(getBody), 401, "unauthenticated")
	c.checkLedger()
}

// M4: only an operator can allow it, within bounds, and a token without it
// stays as it was.
func TestRenewalNeedsAnOperator(t *testing.T) {
	c := newReviewed(t)
	c.issue(`{"ttl_hours":24}`)
	want(t, c.renew(), 403, "not_renewable")
	c.issue(`{"ttl_hours":24,"renewable_days":0}`)
	want(t, c.renew(), 403, "not_renewable")
	path := "/api/v1/agents/" + c.agentID("triage-bot")
	for _, days := range []string{"-1", "91", "1.5", `"7"`, "9223372036854775807"} {
		want(t, c.otto.do("POST", path+"/rotate", `{"renewable_days":`+days+`}`, header("If-Match", `"9"`)), 400, "invalid_request")
		want(t, c.otto.do("POST", "/api/v1/agents", `{"name":"x-bot","owner_id":"`+c.personID("oona")+`","renewable_days":`+days+`}`), 400, "invalid_request")
	}
	made := c.otto.do("POST", "/api/v1/agents", `{"name":"x-bot","owner_id":"`+c.personID("oona")+`","ttl_hours":1,"renewable_days":90}`)
	if made.status != 201 {
		t.Fatalf("create: %d %s", made.status, made.body)
	}
	first := made.json["token"].(string)
	c.ages(time.Minute)
	r := c.renew(bearer(first))
	near(t, "the token", ends(t, r, "expires_at"), time.Hour)
	near(t, "the chain", ends(t, r, "renewable_until"), 90*24*time.Hour)

	// The console and the ledger show it, and never the token.
	secret := r.json["token"].(string)[len(identity.AgentPrefix)+17:]
	shown := c.otto.do("GET", "/api/v1/agents/"+c.agentID("x-bot"), "")
	if strings.Count(shown.body, `"renewable_until":"`) != 2 || strings.Contains(shown.body, secret) {
		t.Errorf("shown as %s", shown.body)
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE position($1 IN payload::text) > 0`, secret); n != 0 || strings.Contains(c.logs.String(), secret) {
		t.Error("the secret of a token was stored or logged")
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE kind = 'agent.renewed' AND payload::jsonb ->> 'actor_id' = $1 AND payload::jsonb -> 'safe_summary' ->> 'renewable_until' IS NOT NULL`, c.agentID("x-bot")); n != 1 {
		t.Error("the ledger does not explain the renewal")
	}

	// A label, a body or another role asks for nothing more.
	want(t, c.renew(header("Authorization", "Bearer "+c.secret(fileReaderToken))), 401, "unauthenticated")
	want(t, c.renew(otherHost), 400, "invalid_host")
	c.checkLedger()
}

// M4: a renewal ends no review, and the old token works for a few minutes only.
func TestRenewalKeepsReviews(t *testing.T) {
	c := newReviewed(t)
	old := c.issue(`{"renewable_days":7}`)
	open, approved := c.ask(closeBody), c.ask(closing("INC-1043", 3))
	c.approve(approved)
	c.ages(time.Minute)
	c.takes(c.renew())
	if err := c.app.core.SweepReviews(t.Context()); err != nil {
		t.Fatal(err)
	}
	want(t, c.resume(approved, closing("INC-1043", 3)), 200, "completed")
	c.approve(open)
	want(t, c.status(open.call, bearer(old)), 200, "approval_required")
	c.ages(5 * time.Minute)
	want(t, c.status(open.call, bearer(old)), 401, "unauthenticated")
	want(t, c.resume(open, closeBody), 200, "completed")
	c.checkLedger()
}

// M4: who renews a token last has the only one. A stolen token cannot go on
// beside its owner without one of them noticing.
func TestStolenTokenDoesNotLiveOn(t *testing.T) {
	c := newReviewed(t)
	shared := c.issue(`{"renewable_days":7}`)
	c.ages(time.Minute)
	thief := c.renew(bearer(shared)).json["token"].(string)
	want(t, c.call(getBody, bearer(thief)), 200, "completed")
	// The owner renews within the five minutes and wins.
	c.ages(time.Minute)
	owner := c.renew(bearer(shared)).json["token"].(string)
	want(t, c.call(getBody, bearer(thief)), 401, "unauthenticated")
	want(t, c.renew(bearer(thief)), 401, "unauthenticated")
	want(t, c.call(getBody, bearer(owner)), 200, "completed")
	// Another renewal of the owner also ends the first token before its time.
	c.ages(time.Minute)
	last := c.renew(bearer(owner)).json["token"].(string)
	want(t, c.renew(bearer(shared)), 401, "unauthenticated")
	want(t, c.call(getBody, bearer(last)), 200, "completed")
	if n := c.count(`SELECT count(*) FROM aegis.credentials WHERE agent_id::text = $1 AND revoked_at IS NULL AND expires_at > now() AND epoch = (SELECT epoch FROM aegis.agents WHERE id::text = $1)`, c.agentID("triage-bot")); n != 2 {
		t.Errorf("%d tokens are valid, want the last one and the one it replaced", n)
	}
}

// M4: disabling an agent and issuing a token as an operator still end every
// token of a chain at once, also against a renewal at the same moment. Enabling
// the agent again does not bring the chain back.
func TestEndOfEveryRenewedToken(t *testing.T) {
	c := newReviewed(t)
	old := c.issue(`{"renewable_days":7}`)
	c.ages(time.Minute)
	next := c.takes(c.renew())
	path := "/api/v1/agents/" + c.agentID("triage-bot")
	change := func(method, path, body string) {
		t.Helper()
		tag := c.otto.do("GET", "/api/v1/agents/"+c.agentID("triage-bot"), "").json["etag"].(string)
		if r := c.otto.do(method, path, body, header("If-Match", `"`+tag+`"`)); r.status != 200 {
			t.Fatalf("%s %s: %d %s", method, path, r.status, r.body)
		}
	}
	change("PATCH", path, `{"status":"disabled"}`)
	for _, token := range []string{old, next} {
		if r := c.renew(bearer(token)); r.status != 401 && r.json["reason"] != "agent_inactive" {
			t.Errorf("a disabled agent: %d %s", r.status, r.body)
		}
	}
	change("PATCH", path, `{"status":"active"}`)
	c.ages(time.Minute)
	want(t, c.renew(bearer(next)), 403, "not_renewable")
	if r := c.otto.do("GET", path, ""); !strings.Contains(r.body, `"renewable_until":null`) || strings.Contains(r.body, `"renewable_until":"`) {
		t.Errorf("the console still promises a renewal: %s", r.body)
	}
	c.ages(24 * time.Hour)
	want(t, c.call(getBody, bearer(next)), 401, "unauthenticated")

	// A token from while the agent was disabled starts a new chain.
	change("PATCH", path, `{"status":"disabled"}`)
	next = c.issue(`{"renewable_days":7}`)
	change("PATCH", path, `{"status":"active"}`)
	c.ages(time.Minute)
	c.takes(c.renew())

	next = c.issue(`{"renewable_days":7}`)
	c.ages(time.Minute)
	var wg sync.WaitGroup
	var got reply
	wg.Go(func() { got = c.renew(bearer(next)) })
	change("POST", path+"/rotate", `{}`)
	wg.Wait()
	if got.status == 200 {
		want(t, c.call(getBody, bearer(got.json["token"].(string))), 401, "unauthenticated")
	} else {
		want(t, got, 401, "unauthenticated")
	}
	c.checkLedger()
}

// M4: many renewals of one token at once make one new token. A loop gets no more
// than one in a minute and leaves nothing else in the ledger.
func TestConcurrentRenewals(t *testing.T) {
	c := newReviewed(t)
	shared := c.issue(`{"renewable_days":7}`)
	want(t, c.renew(bearer(shared)), 429, "rate_limited")
	c.ages(time.Minute)
	events := c.count(`SELECT count(*) FROM aegis.events`)
	got := make([]reply, 8)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() { got[i] = c.renew(bearer(shared)) })
	}
	wg.Wait()
	made := 0
	for _, r := range got {
		if r.status == 200 {
			made++
			want(t, c.call(getBody, bearer(r.json["token"].(string))), 200, "completed")
			want(t, c.renew(bearer(r.json["token"].(string))), 429, "rate_limited")
			continue
		}
		want(t, r, 429, "rate_limited")
		if r.header.Get("Retry-After") != "60" {
			t.Errorf("wait %q seconds", r.header.Get("Retry-After"))
		}
	}
	// The renewal, and the permit and the result of the call.
	if n := c.count(`SELECT count(*) FROM aegis.events`) - events; made != 1 || n != 3 {
		t.Errorf("%d new tokens and %d new events", made, n)
	}
	c.checkLedger()
}

// M4: when the confirmation of a renewal is lost, the agent repeats it with the
// token that it still has.
func TestRenewalWithoutAConfirmation(t *testing.T) {
	var cut *cutter
	c := newReviewed(t, func(config *Config) {
		cut = newCutter(t, config.Database.Port)
		cut.user = "aegis_enforce"
	})
	shared := c.issue(`{"renewable_days":7}`)
	c.ages(time.Minute)
	c.app.close()
	c.config.Database.Port = cut.port
	c.start()
	done := cut.cut(func(s *severed) { lost(s); s.hangUp() })
	want(t, c.renew(bearer(shared)), 503, "storage_unavailable")
	<-done
	if n := c.kinds("agent.renewed"); n != 1 {
		t.Fatalf("%d renewals are stored", n)
	}
	c.ages(time.Minute)
	want(t, c.call(getBody, bearer(c.renew(bearer(shared)).json["token"].(string))), 200, "completed")
	if n := c.kinds("agent.renewed"); n != 2 {
		t.Errorf("%d renewals are stored", n)
	}
	c.checkLedger()
}

// M4: the bounds of a chain hold in the database, and no tenant renews the token
// of another one. TestDatabaseRoles shows what the enforcement role cannot do itself.
func TestDatabaseGuardsRenewal(t *testing.T) {
	c := newReviewed(t)
	c.issue(`{}`)
	for name, sql := range map[string]string{
		"a longer chain":     `UPDATE aegis.credentials SET renewable_until = created_at + interval '91 days', lifetime = '1 hour' WHERE expires_at IS NOT NULL`,
		"a longer token":     `UPDATE aegis.credentials SET renewable_until = created_at + interval '9 days', lifetime = '25 hours' WHERE expires_at IS NOT NULL`,
		"no end":             `UPDATE aegis.credentials SET expires_at = NULL, renewable_until = created_at + interval '9 days', lifetime = '1 hour' WHERE expires_at IS NOT NULL`,
		"no lifetime":        `UPDATE aegis.credentials SET renewable_until = created_at + interval '9 days' WHERE expires_at IS NOT NULL`,
		"past the chain":     `UPDATE aegis.credentials SET renewable_until = created_at + interval '1 hour', lifetime = '1 hour' WHERE expires_at IS NOT NULL`,
		"a token of a human": `UPDATE aegis.credentials SET expires_at = created_at + interval '1 hour', renewable_until = created_at + interval '9 days', lifetime = '1 hour' WHERE principal_type = 'reader'`,
	} {
		if _, err := c.db.Admin(t).Exec(t.Context(), sql); err == nil || !strings.Contains(err.Error(), "credentials_renewal") {
			t.Errorf("%s: %v", name, err)
		}
	}
	other := c.neighbour()
	other.config.Targets, other.config.OIDC = nil, nil
	c.issue(`{"renewable_days":7}`)
	var id string
	if err := c.db.Admin(t).QueryRow(t.Context(), `SELECT id::text FROM aegis.credentials WHERE renewable_until IS NOT NULL`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	db, err := other.config.open(t.Context(), roleEnforce, fileEnforcePassword, 1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = postgres.EnforceStore{DB: db}.InTx(t.Context(), func(ctx context.Context, tx ports.EnforceTx) error {
		_, _, err := tx.RenewCredential(ctx, must(uuid.Parse(id)), uuid.New(), "0123456789abcdef", make([]byte, 32))
		return err
	})
	if !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("another tenant renews it: %v", err)
	}
}

// M4: the release before M4 keeps the tokens of a chain, offers no renewal and
// can still end them. Afterwards the chain goes on.
func TestRollbackBeforeRenewal(t *testing.T) {
	binary := buildPrevious(t, beforeDailyUse)
	var old *previous
	c := newReviewed(t, func(config *Config) { old = newPrevious(t, binary, *config) })
	c.issue(`{"renewable_days":7}`)
	c.ages(time.Minute)
	next := c.takes(c.renew())
	c.app.close()
	old.run("migrate")
	stop := old.serve()
	want(t, old.call(getBody, bearer(next)), 200, "completed")
	if r := old.send("POST", old.agent, "/v1/token", agentHost, "", bearer(next)); r.status != 404 {
		t.Errorf("the old release answers %d %s", r.status, r.body)
	}
	stop()
	c.start()
	c.ages(time.Minute)
	want(t, c.call(getBody, bearer(c.takes(c.renew()))), 200, "completed")
	c.checkLedger()
}
