package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/tests/fixtures/tickets"
)

const reviewClose = "triage-bot incident.close require_approval"

// reviewed is a connected lab whose policy asks for a review before a close.
type reviewed struct {
	*connected
	otto, rita *browser
}

func newReviewed(t *testing.T, change ...func(*Config)) *reviewed {
	t.Helper()
	c := &reviewed{connected: newConnected(t, change...)}
	c.otto, c.rita = c.as("lab-operator"), c.as("lab-reviewer")
	if r := c.grant(c.otto, allowRead, reviewClose); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	return c
}

// pending is one call that waits for a review.
type pending struct {
	call, approval string
	key            func(*http.Request)
}

// ask requests a close and expects a review.
func (c *reviewed) ask(body string) pending {
	c.t.Helper()
	p := pending{key: header("Idempotency-Key", uuid.New().String())}
	r := c.call(body, p.key)
	if r.status != 202 || r.json["state"] != "pending" || r.json["decision"] != "require_approval" || r.json["reason"] != "approval_required" {
		c.t.Fatalf("request: %d %s", r.status, r.body)
	}
	p.call, p.approval = r.json["call_id"].(string), r.json["approval_id"].(string)
	if r.json["status_url"] != "/v1/calls/"+p.call || r.json["expires_at"] == nil {
		c.t.Fatalf("request: %s", r.body)
	}
	return p
}

func (c *reviewed) resume(p pending, body string, change ...func(*http.Request)) reply {
	c.t.Helper()
	return c.call(body, append([]func(*http.Request){p.key, header("Aegis-Approval-ID", p.approval)}, change...)...)
}

func (b *browser) vote(id, etag, vote, reason string) reply {
	b.l.t.Helper()
	return b.do("POST", "/api/v1/approvals/"+id+"/vote", fmt.Sprintf(`{"vote":"%s","reason":"%s"}`, vote, reason), header("If-Match", `"`+etag+`"`))
}

func (c *reviewed) approve(p pending) {
	c.t.Helper()
	if r := c.rita.vote(p.approval, "1", "approve", "matches_ticket"); r.status != 200 || r.json["state"] != "approved" {
		c.t.Fatalf("vote: %d %s", r.status, r.body)
	}
}

// overdue moves a review's times into the past.
func (l *lab) overdue(p pending) {
	l.t.Helper()
	l.rewrite(`UPDATE aegis.approvals SET created_at = created_at - interval '6 minutes', expires_at = expires_at - interval '6 minutes' WHERE id = $1`, p.approval)
}

func (c *reviewed) history(call string) string {
	c.t.Helper()
	var out string
	if err := c.db.Admin(c.t).QueryRow(context.Background(), `SELECT string_agg(kind, ' ' ORDER BY seq) FROM aegis.events WHERE payload ->> 'call_id' = $1`, call).Scan(&out); err != nil {
		c.t.Fatal(err)
	}
	return out
}

// reviewEnds checks what a review says about its call, alone and in the list.
func (c *reviewed) reviewEnds(p pending, state, call, reason string) {
	c.t.Helper()
	one := c.rita.do("GET", "/api/v1/approvals/"+p.approval, "").json
	for _, item := range c.rita.do("GET", "/api/v1/approvals", "").json["items"].([]any) {
		listed := item.(map[string]any)
		if listed["id"] != p.approval {
			continue
		}
		for name, value := range map[string]any{"state": state, "call_state": call, "call_reason": reason} {
			if one[name] != value || listed[name] != value {
				c.t.Errorf("%s is %v in the review and %v in the list, want %v", name, one[name], listed[name], value)
			}
		}
		return
	}
	c.t.Errorf("the review %s is not listed", p.approval)
}

func closing(incident string, version int) string {
	return fmt.Sprintf(`{"integration_id":"lab-tickets","tool":"incident.close","arguments":{"incident_id":"%s","expected_version":%d,"resolution":"resolved"}}`, incident, version)
}

// The whole path of one reviewed write.
func TestReviewedWrite(t *testing.T) {
	c := newReviewed(t)
	p := c.ask(closeBody)
	if r := c.call(closeBody, p.key); r.status != 202 || r.json["replayed"] != true || r.json["approval_id"] != p.approval {
		t.Fatalf("replay: %d %s", r.status, r.body)
	}
	if r := c.resume(p, closeBody); r.status != 202 || r.json["state"] != "pending" {
		t.Fatalf("early resume: %d %s", r.status, r.body)
	}

	list := c.rita.do("GET", "/api/v1/approvals?state=open", "")
	items := list.json["items"].([]any)
	if list.status != 200 || len(items) != 1 {
		t.Fatalf("list: %d %s", list.status, list.body)
	}
	item := items[0].(map[string]any)
	for name, value := range map[string]any{"id": p.approval, "call_id": p.call, "state": "pending", "call_state": "pending", "agent": "triage-bot", "tool": "incident.close",
		"integration_id": "lab-tickets", "target_label": "Lab ticket service", "matched_rule": "rule-1", "policy_revision": "p2", "can_vote": true, "cannot_vote_reason": nil, "etag": "1"} {
		if item[name] != value {
			t.Errorf("%s is %v, want %v", name, item[name], value)
		}
	}
	if facts := fmt.Sprint(item["facts"]); !strings.Contains(facts, "INC-1042") || !strings.Contains(facts, "resolved") {
		t.Errorf("facts %s", facts)
	}
	c.approve(p)
	if s := c.status(p.call); s.status != 200 || s.json["state"] != "approved" {
		t.Fatalf("after the vote: %d %s", s.status, s.body)
	}
	if n := c.tickets.Stats().Requests; n != 0 {
		t.Fatalf("a vote sent %d requests", n)
	}
	// Without the approval ID the retry only reports.
	if r := c.call(closeBody, p.key); r.status != 202 || r.json["state"] != "approved" || c.tickets.Stats().Requests != 0 {
		t.Fatalf("retry: %d %s", r.status, r.body)
	}

	r := c.resume(p, closeBody)
	if r.status != 200 || r.json["state"] != "succeeded" || r.json["decision"] != "allow" || r.json["call_id"] != p.call {
		t.Fatalf("resume: %d %s", r.status, r.body)
	}
	stats := c.tickets.Stats()
	if stats.Requests != 1 || stats.Effects != 1 || stats.Credentials["write"] != 1 || stats.Credentials["read"] != 0 ||
		stats.Recent[0].IdempotencyKey != p.call || !strings.Contains(stats.Recent[0].IfMatch, "7") {
		t.Fatalf("the target saw %+v", stats)
	}
	if again := c.resume(p, closeBody); again.status != 200 || again.json["replayed"] != true || c.tickets.Stats().Requests != 1 {
		t.Fatalf("second resume: %d %s", again.status, again.body)
	}
	if got := c.history(p.call); got != "approval.requested approval.granted approval.consumed call.permitted call.succeeded" {
		t.Errorf("history %s", got)
	}
	// The agent learns the outcome, never who decided or why.
	for _, body := range []string{r.body, c.status(p.call).body} {
		if strings.Contains(body, "ita") || strings.Contains(body, "matches_ticket") {
			t.Errorf("the agent sees the reviewer: %s", body)
		}
	}
	decided := c.rita.do("GET", "/api/v1/approvals?state=decided", "")
	if !strings.Contains(decided.body, `"state":"consumed"`) || !strings.Contains(decided.body, "Rita Reviewer") || !strings.Contains(decided.body, `"cannot_vote_reason":"already_decided"`) {
		t.Errorf("decided: %s", decided.body)
	}
	detail := c.otto.do("GET", "/api/v1/calls/"+p.call, "")
	if detail.json["approval_id"] != p.approval || detail.json["can_reconcile"] != false || detail.json["target_receipt_ref"] == nil {
		t.Errorf("detail: %s", detail.body)
	}
	c.checkLedger()
}

// A reviewer reads the call behind a review and no other.
func TestReviewerEvidence(t *testing.T) {
	c := newReviewed(t)
	// This person is a reviewer and nothing else.
	c.apply(`{"people":[{"slug":"rhea","display_name":"Rhea Reviewer","issuer":"` + c.config.OIDC.Issuer + `","subject":"lab-stranger","status":"active","roles":["reviewer"]}],"integrations":[]}`)
	rhea := c.as("lab-stranger")
	p := c.ask(closeBody)
	read := c.call(getBody)
	if read.status != 200 {
		t.Fatalf("read: %d %s", read.status, read.body)
	}
	if r := rhea.do("GET", "/api/v1/calls/"+p.call, ""); r.status != 200 || r.json["approval_id"] != p.approval || r.json["can_reconcile"] != false {
		t.Errorf("the reviewed call: %d %s", r.status, r.body)
	}
	want(t, rhea.do("GET", "/api/v1/calls/"+read.json["call_id"].(string), ""), 404, "not_found")
	want(t, rhea.do("GET", "/api/v1/events", ""), 403, "forbidden")
	// The facts keep their place, so a review looks the same at every refresh.
	first := rhea.do("GET", "/api/v1/approvals/"+p.approval, "")
	for range 20 {
		if next := rhea.do("GET", "/api/v1/approvals/"+p.approval, ""); next.body != first.body {
			t.Fatalf("the answer changed:\n%s\n%s", first.body, next.body)
		}
	}
}

func (l *lab) publicKey() string { return filepath.Join(l.config.SecretsDir, fileVerifyKey) }

// checkLedger verifies the whole ledger with the offline check.
func (l *lab) checkLedger() {
	l.t.Helper()
	// Every call record says what its signed events say.
	reader, before := l.signIn(), ""
	for {
		page := reader.do("GET", "/api/v1/events?limit=100"+before, "")
		seen := map[string]bool{}
		for _, item := range page.json["items"].([]any) {
			if call, ok := item.(map[string]any)["call_id"].(string); ok && !seen[call] {
				seen[call] = true
				if r := reader.do("GET", "/api/v1/calls/"+call, ""); r.status != 200 || r.json["verification"].(map[string]any)["status"] == "mismatch" {
					l.t.Errorf("call %s: %d %s", call, r.status, r.body)
				}
			}
		}
		if page.json["has_more"] != true {
			break
		}
		before = "&before_seq=" + page.json["next_before_seq"].(string)
	}
	var out bytes.Buffer
	if err := export(l.t.Context(), l.config, 0, 0, &out); err != nil {
		l.t.Fatal(err)
	}
	trusted, err := loadPublicKeys([]string{l.publicKey()})
	if err != nil {
		l.t.Fatal(err)
	}
	first := evidence.Verify(trusted, nil, bytes.NewReader(out.Bytes()))
	if first.Last == nil || first.Last.Seq != fmt.Sprint(l.count(`SELECT max(seq) FROM aegis.events`)) {
		l.t.Fatalf("the ledger does not verify: %+v", first)
	}
	if report := evidence.Verify(trusted, first.Last, bytes.NewReader(out.Bytes())); report.Status != evidence.Verified {
		l.t.Errorf("the ledger does not verify: %+v", report)
	}
}

// A grant works once, whatever the timing.
func TestConcurrentResume(t *testing.T) {
	c := newReviewed(t)
	for round := range 3 {
		body := []string{closing("INC-1042", 7), closing("INC-1043", 3), closing("INC-1044", 12)}[round]
		p := c.ask(body)
		c.approve(p)
		start := make(chan struct{})
		var group sync.WaitGroup
		for range 8 {
			group.Go(func() {
				<-start
				if r := c.resume(p, body); r.json["state"] == "pending" || r.json["state"] == "approved" || r.json["call_id"] != p.call {
					t.Errorf("resume: %d %s", r.status, r.body)
				}
			})
		}
		close(start)
		group.Wait()
		if n := strings.Count(c.history(p.call), "call.permitted"); n != 1 {
			t.Errorf("%d permits", n)
		}
	}
	if s := c.tickets.Stats(); s.Closes != 3 {
		t.Errorf("the target saw %d closes for 3 grants", s.Closes)
	}
}

// Who may decide, and when.
func TestVotes(t *testing.T) {
	c := newReviewed(t)
	c.apply(`{"people":[{"slug":"triage-owner","display_name":"Triage Owner","issuer":"` + c.config.OIDC.Issuer + `","subject":"lab-stranger","status":"active","roles":["reviewer"]}],"integrations":[]}`)
	owner, ana := c.as("lab-stranger"), c.as("lab-analyst")
	p := c.ask(closeBody)
	path := "/api/v1/approvals/" + p.approval

	want(t, owner.vote(p.approval, "1", "approve", "matches_ticket"), 403, "owner_cannot_review")
	want(t, c.otto.vote(p.approval, "1", "approve", "matches_ticket"), 403, "operator_cannot_review")
	want(t, ana.vote(p.approval, "1", "approve", "matches_ticket"), 403, "forbidden")
	want(t, c.rita.do("POST", path+"/vote", `{"vote":"approve","reason":"matches_ticket"}`), 428, "precondition_required")
	want(t, c.rita.vote(p.approval, "2", "approve", "matches_ticket"), 412, "stale")
	want(t, c.rita.vote(p.approval, "1", "approve", "not_needed"), 400, "invalid_request")
	want(t, c.rita.vote(p.approval, "1", "reject", "matches_ticket"), 400, "invalid_request")
	want(t, c.rita.vote(p.approval, "1", "maybe", "matches_ticket"), 400, "invalid_request")
	want(t, c.rita.vote(uuid.New().String(), "1", "approve", "matches_ticket"), 404, "not_found")
	want(t, c.rita.do("POST", path+"/vote", `{"vote":"approve","reason":"matches_ticket"}`, header("If-Match", `"1"`), header("X-CSRF-Token", "")), 403, "csrf_required")
	want(t, c.manage("POST", path+"/vote", `{"vote":"approve","reason":"matches_ticket"}`, header("If-Match", `"1"`)), 401, "unauthenticated")
	if r := owner.do("GET", path, ""); r.json["can_vote"] != false || r.json["cannot_vote_reason"] != "owner_cannot_review" {
		t.Errorf("the owner sees %s", r.body)
	}
	// Whoever published the policy cannot approve under it, whatever their
	// role is by now.
	c.apply(`{"people":[{"slug":"otto","display_name":"Otto Operator","issuer":"` + c.config.OIDC.Issuer + `","subject":"lab-operator","status":"active","roles":["reviewer"]}],"integrations":[]}`)
	want(t, c.as("lab-operator").vote(p.approval, "1", "approve", "matches_ticket"), 403, "publisher_cannot_review")
	if c.kinds("approval.granted") != 0 {
		t.Fatal("a refused vote counted")
	}

	// Two votes at the same time: one decides.
	var group sync.WaitGroup
	results := make([]reply, 6)
	for i := range results {
		group.Go(func() { results[i] = c.rita.vote(p.approval, "1", "reject", "wrong_target") })
	}
	group.Wait()
	won := 0
	for _, r := range results {
		if r.status == 200 {
			won++
		} else if r.status != 409 {
			t.Errorf("late vote: %d %s", r.status, r.body)
		}
	}
	if won != 1 || c.kinds("approval.rejected") != 1 {
		t.Errorf("%d votes counted", won)
	}
	want(t, c.rita.vote(p.approval, "2", "approve", "matches_ticket"), 409, "already_decided")
	r := c.resume(p, closeBody)
	if r.status != 403 || r.json["state"] != "rejected" || r.json["reason"] != "approval_rejected" || strings.Contains(r.body, "wrong_target") {
		t.Errorf("resume after a rejection: %d %s", r.status, r.body)
	}
	if s := c.status(p.call); s.status != 200 || s.json["state"] != "rejected" {
		t.Errorf("status: %d %s", s.status, s.body)
	}

	// The deadline counts before the sweep has run.
	p = c.ask(closeBody)
	c.overdue(p)
	want(t, c.rita.vote(p.approval, "1", "approve", "matches_ticket"), 410, "approval_expired")
	if r := c.rita.do("GET", "/api/v1/approvals/"+p.approval, ""); r.json["state"] != "expired" || r.json["can_vote"] != false {
		t.Errorf("overdue review: %s", r.body)
	}
	if n := c.tickets.Stats().Requests; n != 0 {
		t.Errorf("the target saw %d requests", n)
	}
}

func TestReviewRouteBinding(t *testing.T) {
	c := newReviewed(t, func(cfg *Config) {
		// Two valid names for the same synthetic server let us count every send.
		cfg.Targets["alternate"] = cfg.Targets["lab"]
	})
	p := c.ask(closeBody)
	c.approve(p)
	c.rewrite(`UPDATE aegis.integration_revisions SET target_ref = 'alternate' WHERE target_ref = 'lab'`)
	for range 2 {
		want(t, c.resume(p, closeBody), 409, "approval_invalidated")
	}
	if n := c.tickets.Stats().Requests; n != 0 {
		t.Fatalf("the target saw %d requests", n)
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE kind = 'approval.invalidated' AND payload -> 'safe_summary' ->> 'cause' = 'binding_changed'`); n != 1 {
		t.Fatalf("got %d binding invalidations", n)
	}
}

// A grant dies with anything it relied on.
func TestGrantLapses(t *testing.T) {
	agentChange := func(body string) func(*reviewed, pending) {
		return func(c *reviewed, _ pending) {
			r := c.otto.do("PATCH", "/api/v1/agents/"+c.agentID("triage-bot"), body, header("If-Match", `"1"`))
			if r.status != 200 {
				c.t.Fatalf("change: %d %s", r.status, r.body)
			}
		}
	}
	rotate := func(c *reviewed, _ pending) {
		r := c.otto.do("POST", "/api/v1/agents/"+c.agentID("triage-bot")+"/rotate", `{}`, header("If-Match", `"1"`))
		if r.status != 200 {
			c.t.Fatalf("rotate: %d %s", r.status, r.body)
		}
		write(c.t, filepath.Join(c.config.SecretsDir, fileAgentToken), r.json["token"].(string))
	}
	cases := map[string]struct {
		change func(*reviewed, pending)
		status int
		reason string
		cause  string
	}{
		"deadline":         {func(c *reviewed, p pending) { c.overdue(p) }, 410, "approval_expired", "overdue"},
		"rotated token":    {rotate, 409, "approval_invalidated", "agent_changed"},
		"new policy":       {func(c *reviewed, _ pending) { c.grant(c.otto, allowRead, reviewClose, "triage-bot incident.get deny") }, 409, "approval_invalidated", "policy_changed"},
		"policy withdrawn": {func(c *reviewed, _ pending) { c.grant(c.otto, denyClose) }, 409, "approval_invalidated", "policy_changed"},
		"new integration revision": {func(c *reviewed, _ pending) {
			c.apply(`{"people":[],"integrations":` + strings.Replace(ticketsIntegration, "Lab ticket service", "Moved ticket service", 1) + `}`)
		}, 409, "approval_invalidated", "integration_changed"},
		"reviewer removed": {func(c *reviewed, _ pending) {
			c.apply(`{"people":[{"slug":"rita","display_name":"Rita Reviewer","issuer":"` + c.config.OIDC.Issuer + `","subject":"lab-reviewer","status":"disabled","roles":[]}],"integrations":[]}`)
		}, 409, "approval_invalidated", "reviewer_changed"},
		"reviewer removed and restored": {func(c *reviewed, _ pending) {
			c.apply(c.person("rita", "Rita Reviewer", "lab-reviewer", "disabled", ""))
			c.apply(c.person("rita", "Rita Reviewer", "lab-reviewer", "active", `"reviewer","analyst"`))
		}, 409, "approval_invalidated", "reviewer_changed"},
		"role taken and given back": {func(c *reviewed, _ pending) {
			c.apply(c.person("rita", "Rita Reviewer", "lab-reviewer", "active", `"analyst"`))
			c.apply(c.person("rita", "Rita Reviewer", "lab-reviewer", "active", `"reviewer","analyst"`))
		}, 409, "approval_invalidated", "reviewer_changed"},
		"another sign-in identity": {func(c *reviewed, _ pending) {
			c.apply(c.person("rita", "Rita Reviewer", "lab-stranger", "active", `"reviewer","analyst"`))
		}, 409, "approval_invalidated", "reviewer_changed"},
		"agent disabled and enabled": {func(c *reviewed, p pending) {
			agentChange(`{"status":"disabled"}`)(c, p)
			r := c.otto.do("PATCH", "/api/v1/agents/"+c.agentID("triage-bot"), `{"status":"active"}`, header("If-Match", `"2"`))
			if r.status != 200 {
				c.t.Fatalf("enable: %d %s", r.status, r.body)
			}
		}, 409, "approval_invalidated", "agent_changed"},
		"reviewer became operator": {func(c *reviewed, _ pending) {
			c.apply(`{"people":[{"slug":"rita","display_name":"Rita Reviewer","issuer":"` + c.config.OIDC.Issuer + `","subject":"lab-reviewer","status":"active","roles":["operator"]}],"integrations":[]}`)
		}, 409, "approval_invalidated", "reviewer_changed"},
	}
	for name, x := range cases {
		t.Run(name, func(t *testing.T) {
			c := newReviewed(t)
			p := c.ask(closeBody)
			c.approve(p)
			x.change(c, p)
			want(t, c.resume(p, closeBody), x.status, x.reason)
			// The answer is final, and the resource is free again.
			want(t, c.resume(p, closeBody), x.status, x.reason)
			if n := c.count(`SELECT count(*) FROM aegis.events WHERE kind IN ('approval.expired', 'approval.invalidated') AND payload ->> 'actor_type' = 'system' AND payload -> 'safe_summary' ->> 'cause' = $1`, x.cause); n != 1 {
				t.Errorf("%d events with cause %s", n, x.cause)
			}
			if n := c.tickets.Stats().Requests; n != 0 {
				t.Errorf("the target saw %d requests", n)
			}
		})
	}
	t.Run("unrelated change", func(t *testing.T) {
		c := newReviewed(t)
		p := c.ask(closeBody)
		c.approve(p)
		c.apply(c.person("rita", "Rita R. Reviewer", "lab-reviewer", "active", `"reviewer"`))
		if r := c.resume(p, closeBody); r.status != 200 {
			t.Errorf("resume: %d %s", r.status, r.body)
		}
	})
	t.Run("disabled agent", func(t *testing.T) {
		c := newReviewed(t)
		p := c.ask(closeBody)
		c.approve(p)
		agentChange(`{"status":"disabled"}`)(c, p)
		want(t, c.resume(p, closeBody), 403, "agent_inactive")
		if err := c.app.core.SweepReviews(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := c.history(p.call); !strings.HasSuffix(got, "approval.invalidated") {
			t.Errorf("history %s", got)
		}
	})
	t.Run("another request", func(t *testing.T) {
		c := newReviewed(t)
		p, other := c.ask(closeBody), c.ask(closing("INC-1043", 3))
		c.approve(p)
		want(t, c.resume(p, closing("INC-1042", 8)), 409, "idempotency_mismatch")
		want(t, c.resume(p, closing("INC-1043", 3)), 409, "idempotency_mismatch")
		want(t, c.resume(other, closing("INC-1043", 3), header("Aegis-Approval-ID", p.approval)), 409, "approval_mismatch")
		want(t, c.call(closeBody, header("Aegis-Approval-ID", p.approval)), 409, "approval_mismatch")
		want(t, c.call(getBody, header("Aegis-Approval-ID", p.approval)), 409, "approval_mismatch")
		for _, value := range []string{"x", "00000000-0000-0000-0000-000000000000", strings.ToUpper(p.approval) + "0"} {
			want(t, c.resume(p, closeBody, header("Aegis-Approval-ID", value)), 400, "invalid_request")
		}
		want(t, c.resume(p, closeBody, func(r *http.Request) { r.Header.Add("Aegis-Approval-ID", p.approval) }), 400, "invalid_request")
		if n := c.tickets.Stats().Requests; n != 0 {
			t.Errorf("the target saw %d requests", n)
		}
		if r := c.resume(p, closeBody); r.status != 200 {
			t.Errorf("the grant was lost: %d %s", r.status, r.body)
		}
	})
}

// The sweep closes what nobody uses.
func TestReviewSweep(t *testing.T) {
	c := newReviewed(t)
	p, open := c.ask(closeBody), c.ask(closing("INC-1043", 3))
	c.approve(p)
	c.overdue(p)
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			if err := c.app.core.SweepReviews(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if c.kinds("approval.expired") != 1 || c.kinds("approval.invalidated") != 0 {
		t.Errorf("%d expired, %d invalidated", c.kinds("approval.expired"), c.kinds("approval.invalidated"))
	}
	if s := c.status(open.call); s.json["state"] != "pending" {
		t.Errorf("the open review: %s", s.body)
	}
	// A new request for the same resource closes an overdue review itself.
	p = c.ask(closeBody)
	c.overdue(p)
	if s := c.status(p.call); s.json["state"] != "expired" {
		t.Errorf("status before the sweep: %s", s.body)
	}
	c.reviewEnds(p, "expired", "expired", "approval_expired")
	c.ask(closeBody)
	if c.kinds("approval.expired") != 2 {
		t.Error("the overdue review was not closed")
	}
}

// Reviewers are not flooded.
func TestReviewLimits(t *testing.T) {
	c := newReviewed(t)
	c.ask(closeBody)
	want(t, c.call(closeBody), 409, "review_pending")
	for i := range 4 {
		c.ask(closing(fmt.Sprintf("INC-%d", 2000+i), 7))
	}
	want(t, c.call(closing("INC-2010", 7)), 429, "too_many_pending")
	if n := c.calls(); n != 5 {
		t.Errorf("%d stored calls", n)
	}
	t.Run("in parallel", func(t *testing.T) {
		c := newReviewed(t)
		var group sync.WaitGroup
		var accepted, refused atomic.Int32
		for i := range 24 {
			group.Go(func() {
				switch r := c.call(closing(fmt.Sprintf("INC-%d", 3000+i), 7)); {
				case r.status == 202:
					accepted.Add(1)
				case r.status == 429 && r.json["reason"] == "too_many_pending":
					refused.Add(1)
				default:
					t.Errorf("%d %s", r.status, r.body)
				}
			})
		}
		group.Wait()
		if n := c.count(`SELECT count(*) FROM aegis.approvals WHERE state = 'pending'`); n != 5 || accepted.Load() != 5 || refused.Load() != 19 {
			t.Errorf("%d open reviews, %d accepted, %d refused", n, accepted.Load(), refused.Load())
		}
	})
}

// Parallel requests cannot open two reviews for one resource.
func TestParallelRequests(t *testing.T) {
	c := newReviewed(t)
	var group sync.WaitGroup
	var mu sync.Mutex
	answers := map[int]int{}
	for range 10 {
		group.Go(func() {
			r := c.call(closeBody)
			mu.Lock()
			defer mu.Unlock()
			answers[r.status]++
			if r.status == 409 && r.json["reason"] != "review_pending" {
				t.Errorf("%s", r.body)
			}
		})
	}
	group.Wait()
	if answers[202] != 1 || answers[409] != 9 {
		t.Errorf("answers %v", answers)
	}
	if n := c.count(`SELECT count(*) FROM aegis.approvals`); n != 1 {
		t.Errorf("%d reviews", n)
	}
}

// Equal requests that arrive together all get the one stored call.
func TestEqualRequests(t *testing.T) {
	c := newReviewed(t)
	key := header("Idempotency-Key", uuid.New().String())
	// Every request finds no stored call and then waits for its turn.
	release := c.hold(`SELECT pg_advisory_xact_lock(hashtextextended('aegis.reviews:` + c.agentID("triage-bot") + `', 0))`)
	answers := make([]reply, enforceConns)
	var group sync.WaitGroup
	for i := range answers {
		group.Go(func() { answers[i] = c.call(closeBody, key) })
	}
	c.waiting(len(answers))
	release()
	group.Wait()
	for _, r := range answers {
		if r.status != 202 || r.json["state"] != "pending" || r.json["call_id"] != answers[0].json["call_id"] || r.json["approval_id"] != answers[0].json["approval_id"] {
			t.Errorf("answer %d %s", r.status, r.body)
		}
	}
	if calls, reviews, rejected := c.calls(), c.kinds("approval.requested"), c.kinds("request.rejected"); calls != 1 || reviews != 1 || rejected != 0 {
		t.Errorf("%d calls, %d reviews, %d rejections", calls, reviews, rejected)
	}
	want(t, c.call(closeBody), 409, "review_pending")
	want(t, c.call(closing("INC-1042", 8), key), 409, "idempotency_mismatch")
	if n := c.kinds("request.rejected"); n != 2 {
		t.Errorf("%d rejections", n)
	}
}

// The target refuses a version that the reviewer did not see.
func TestChangedTarget(t *testing.T) {
	c := newReviewed(t)
	body := closing("INC-1042", 6)
	p := c.ask(body)
	c.approve(p)
	r := c.resume(p, body)
	if r.status != 409 || r.json["state"] != "failed" || r.json["reason"] != "target_conflict" {
		t.Fatalf("resume: %d %s", r.status, r.body)
	}
	if s := c.tickets.Stats(); s.Effects != 0 || s.Closes != 1 {
		t.Errorf("the target saw %+v", s)
	}
	// The grant is spent. Another attempt needs another review.
	if r := c.resume(p, body); r.json["replayed"] != true || c.tickets.Stats().Closes != 1 {
		t.Errorf("second resume: %s", r.body)
	}
}

// A lost response is never guessed and never resent.
func TestLostWrite(t *testing.T) {
	for _, fault := range []tickets.FaultMode{tickets.FaultDropAfter, tickets.FaultDropBefore, tickets.FaultHTTP500, tickets.FaultHTTP500After, tickets.FaultMalformed, tickets.FaultWrongID, tickets.FaultOversize, tickets.FaultRedirect} {
		t.Run(string(fault), func(t *testing.T) {
			c := newReviewed(t)
			p := c.ask(closeBody)
			c.approve(p)
			if err := c.tickets.SetFault(fault, 1); err != nil {
				t.Fatal(err)
			}
			r := c.resume(p, closeBody)
			if r.status != 504 || r.json["state"] != "unknown" || r.json["reason"] != "outcome_unknown" || r.json["result"] != nil {
				t.Fatalf("resume: %d %s", r.status, r.body)
			}
			if r := c.resume(p, closeBody); r.json["state"] != "unknown" || c.tickets.Stats().Closes != 1 {
				t.Fatalf("retry: %s, %d closes", r.body, c.tickets.Stats().Closes)
			}
		})
	}
	// Both faults hide a close that really happened.
	reconciled := func(t *testing.T, fault tickets.FaultMode) {
		c := newReviewed(t)
		p := c.ask(closeBody)
		c.approve(p)
		if err := c.tickets.SetFault(fault, 1); err != nil {
			t.Fatal(err)
		}
		if r := c.resume(p, closeBody); r.json["state"] != "unknown" {
			t.Fatalf("resume: %d %s", r.status, r.body)
		}
		if in, _ := c.tickets.Incident("INC-1042"); in.Status != tickets.StatusClosed || in.Version != 8 {
			t.Fatalf("the ticket is %s at version %d", in.Status, in.Version)
		}
		want(t, c.call(closing("INC-1042", 8)), 409, "write_unresolved")
		if n := c.count(`SELECT count(*) FROM aegis.approvals`); n != 1 {
			t.Errorf("%d reviews", n)
		}
		receipt, ok := c.tickets.Receipt(p.call)
		if !ok {
			t.Fatal("the target has no receipt")
		}
		path, body := "/api/v1/calls/"+p.call+"/reconcile", `{"effect":"effect_confirmed","receipt_ref":"`+receipt.Ref+`"}`
		want(t, c.rita.do("POST", path, body), 403, "forbidden")
		for _, bad := range []string{`{"effect":"done","receipt_ref":"r-12345"}`, `{"effect":"no_effect","receipt_ref":""}`, `{"effect":"no_effect","receipt_ref":"<b>x</b>"}`, `{"effect":"no_effect"}`} {
			want(t, c.otto.do("POST", path, bad), 400, "invalid_request")
		}
		// Nobody knows yet when it ended, so the call has no end.
		if r := c.otto.do("GET", "/api/v1/calls/"+p.call, ""); r.json["can_reconcile"] != true || r.json["completed_at"] != nil {
			t.Errorf("detail %s", r.body)
		}
		r := c.otto.do("POST", path, body)
		done, _ := r.json["reconciliation"].(map[string]any)
		if r.status != 200 || r.json["state"] != "reconciled" || r.json["reason"] != "effect_confirmed" || done["receipt_ref"] != receipt.Ref || done["by"] != "Otto Operator" {
			t.Fatalf("reconcile: %d %s", r.status, r.body)
		}
		// The end is the settlement, and not the moment when the effect became unknown.
		for _, e := range r.json["events"].([]any) {
			event := e.(map[string]any)
			ended, _ := r.json["completed_at"].(string)
			if event["kind"] == "call.unknown" && ended <= event["at"].(string) {
				t.Errorf("completed at %q, unknown at %s", ended, event["at"])
			}
		}
		want(t, c.otto.do("POST", path, body), 409, "not_unknown")
		if got := c.history(p.call); !strings.HasSuffix(got, "call.permitted call.unknown call.reconciled") {
			t.Errorf("history %s", got)
		}
		if s := c.status(p.call); s.status != 200 || s.json["state"] != "reconciled" {
			t.Errorf("status %d %s", s.status, s.body)
		}
		c.reviewEnds(p, "consumed", "reconciled", "effect_confirmed")
		want(t, c.call(closeBody, p.key), 200, "effect_confirmed")
		if n := c.tickets.Stats().Closes; n != 1 {
			t.Errorf("%d closes", n)
		}
		c.ask(closing("INC-1042", 8))
	}
	// The write did not happen, so repeating it must not look like a success.
	t.Run("no effect", func(t *testing.T) {
		c := newReviewed(t)
		p := c.ask(closeBody)
		c.approve(p)
		if err := c.tickets.SetFault(tickets.FaultDropBefore, 1); err != nil {
			t.Fatal(err)
		}
		want(t, c.resume(p, closeBody), 504, "outcome_unknown")
		want(t, c.otto.do("POST", "/api/v1/calls/"+p.call+"/reconcile", `{"effect":"no_effect","receipt_ref":"checked-1"}`), 200, "no_effect")
		for _, r := range []reply{c.call(closeBody, p.key), c.resume(p, closeBody)} {
			want(t, r, 502, "no_effect")
			if r.json["state"] != "reconciled" || r.json["replayed"] != true {
				t.Errorf("repeated: %s", r.body)
			}
		}
		want(t, c.status(p.call), 200, "no_effect")
		// The review says it too. "Reconciled" alone would look like a success.
		c.reviewEnds(p, "consumed", "reconciled", "no_effect")
		if s := c.tickets.Stats(); s.Effects != 0 || s.Closes != 1 {
			t.Errorf("the target saw %+v", s)
		}
	})
	for _, fault := range []tickets.FaultMode{tickets.FaultDropAfter, tickets.FaultHTTP500After} {
		t.Run("reconciled "+string(fault), func(t *testing.T) { reconciled(t, fault) })
	}
	t.Run("crash", func(t *testing.T) {
		c := newReviewed(t)
		p := c.ask(closeBody)
		c.approve(p)
		c.exec(`ALTER TABLE aegis.events ADD CONSTRAINT broken CHECK (kind <> 'call.succeeded') NOT VALID`)
		if r := c.resume(p, closeBody); r.status != 504 || r.json["state"] != "dispatching" || r.json["reason"] != "outcome_unknown" {
			t.Fatalf("unrecorded outcome: %d %s", r.status, r.body)
		}
		want(t, c.call(closing("INC-1042", 8)), 409, "write_unresolved")
		if err := c.app.core.Sweep(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		if s := c.status(p.call); s.json["state"] != "unknown" {
			t.Fatalf("after recovery: %s", s.body)
		}
		if n := c.tickets.Stats().Closes; n != 1 {
			t.Errorf("%d closes", n)
		}
	})
}

// Neither listener's database role can bypass the review.
func TestReviewBypassInDatabase(t *testing.T) {
	c := newReviewed(t)
	p, granted := c.ask(closeBody), c.ask(closing("INC-1043", 3))
	c.approve(granted)
	ctx := context.Background()
	run := func(role string, statements ...string) error {
		tx, err := c.db.As(t, role).Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT set_config('aegis.tenant_id', $1, true)`, c.config.TenantID.String()); err != nil {
			t.Fatal(err)
		}
		for _, sql := range statements {
			tag, err := tx.Exec(ctx, strings.NewReplacer("$call", "'"+p.call+"'", "$review", "'"+p.approval+"'", "$granted", "'"+granted.approval+"'", "$ready", "'"+granted.call+"'").Replace(sql))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return fmt.Errorf("no row changed")
			}
		}
		return nil
	}
	const vote = `UPDATE aegis.approvals SET state = 'approved', version = 2, reviewer_id = (SELECT id FROM aegis.people WHERE slug = 'rita'), vote_reason = 'matches_ticket', voted_at = now() WHERE id = $review`
	for name, x := range map[string]struct {
		role string
		sql  []string
	}{
		"enforcement votes":            {"enforce", []string{`UPDATE aegis.approvals SET state = 'approved', version = 2 WHERE id = $review`}},
		"enforcement approves a call":  {"enforce", []string{`UPDATE aegis.calls SET state = 'approved' WHERE id = $call`}},
		"enforcement skips the review": {"enforce", []string{`UPDATE aegis.calls SET state = 'dispatching', decision = 'allow', dispatched_at = now() WHERE id = $call`}},
		"enforcement skips consuming":  {"enforce", []string{`UPDATE aegis.calls SET state = 'dispatching', decision = 'allow', dispatched_at = now() WHERE id = $ready`}},
		"enforcement extends":          {"enforce", []string{`UPDATE aegis.approvals SET expires_at = now() + interval '1 day' WHERE id = $review`}},
		"enforcement names a reviewer": {"enforce", []string{`UPDATE aegis.approvals SET reviewer_id = owner_id WHERE id = $review`}},
		"enforcement reconciles":       {"enforce", []string{`UPDATE aegis.calls SET state = 'reconciled' WHERE id = $call`}},
		"enforcement starts a write": {"enforce", []string{`INSERT INTO aegis.calls SELECT (jsonb_populate_record(c, jsonb_build_object('id', gen_random_uuid(), 'state', 'dispatching', 'decision', 'allow',
			'dispatched_at', now(), 'resource', 'INC-9', 'retry_digest', '\x' || repeat('ab', 32)))).* FROM aegis.calls c WHERE id = $call`}},
		"enforcement reuses a grant": {"enforce", []string{`UPDATE aegis.approvals SET state = 'consumed', version = 3, closed_at = now() WHERE id = $granted`,
			`UPDATE aegis.approvals SET state = 'consumed', version = 4 WHERE id = $granted`}},
		"management dispatches":           {"manage", []string{`UPDATE aegis.calls SET state = 'dispatching' WHERE id = $ready`}},
		"management consumes":             {"manage", []string{`UPDATE aegis.approvals SET state = 'consumed', version = 3 WHERE id = $granted`}},
		"management completes":            {"manage", []string{`UPDATE aegis.calls SET state = 'succeeded' WHERE id = $call`}},
		"management approves only a call": {"manage", []string{`UPDATE aegis.calls SET state = 'approved' WHERE id = $call`}},
		"management opens a review":       {"manage", []string{`INSERT INTO aegis.approvals SELECT * FROM aegis.approvals WHERE id = $review`}},
		"management rewrites a vote":      {"manage", []string{vote, `UPDATE aegis.approvals SET vote_reason = 'verified_with_requester' WHERE id = $review`}},
		"management lets the owner vote":  {"manage", []string{`UPDATE aegis.approvals SET state = 'approved', version = 2, reviewer_id = owner_id, vote_reason = 'matches_ticket', voted_at = now() WHERE id = $review`}},
		"management unfreezes":            {"manage", []string{`UPDATE aegis.tenants SET frozen_at = NULL`}},
		"management confirms a ledger":    {"manage", []string{`INSERT INTO aegis.checkpoints (tenant_id, id, seq, tag, status, verifier, reported_at) VALUES (aegis.current_tenant(), gen_random_uuid(), 9000000, decode(repeat('00', 64), 'hex'), 'verified', 'x', '2099-01-01')`}},
		"management invents a position":   {"manage", []string{`SELECT 1 / aegis.record_checkpoint(gen_random_uuid(), 9000000, decode(repeat('00', 64), 'hex'), 'verified', 'x')::int`}},
		"management retimes an agent":     {"manage", []string{`UPDATE aegis.agents SET standing_since = '2000-01-01'`}},
		"enforcement freezes":             {"enforce", []string{`SELECT aegis.freeze_dispatch('x')`}},
		"enforcement confirms a ledger":   {"enforce", []string{`INSERT INTO aegis.checkpoints (tenant_id, id, seq, tag, status, verifier) VALUES (aegis.current_tenant(), gen_random_uuid(), 1, decode(repeat('00', 64), 'hex'), 'verified', 'x')`}},
	} {
		if err := run(x.role, x.sql...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The same kind of statement works on the intended path, so the refusals
	// above do not come from a broken statement.
	if err := run("manage", vote, `UPDATE aegis.calls SET state = 'approved' WHERE id = $call`); err != nil {
		t.Errorf("a regular vote is refused: %v", err)
	}
	if err := run("enforce", `UPDATE aegis.approvals SET state = 'consumed', version = 3, closed_at = now() WHERE id = $granted`,
		`UPDATE aegis.calls SET state = 'dispatching', decision = 'allow', dispatched_at = now() WHERE id = $ready`); err != nil {
		t.Errorf("a regular reservation is refused: %v", err)
	}
	c.overdue(p)
	if err := run("manage", vote); err == nil {
		t.Error("a late vote is accepted")
	}
}

// keyPair writes a certificate and its key, signed by parent or by itself.
func keyPair(t *testing.T, dir, name string, parent *x509.Certificate, signer *ecdsa.PrivateKey, usage x509.ExtKeyUsage) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, DNSNames: []string{"localhost"}}
	if parent == nil {
		parent, signer = template, key
		template.IsCA, template.BasicConstraintsValid, template.KeyUsage, template.ExtKeyUsage = true, true, x509.KeyUsageCertSign, nil
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, name+".crt"), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	write(t, filepath.Join(dir, name+".key"), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})))
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}

// watched is a lab with the independent verifier.
type watched struct {
	*reviewed
	dir  string
	url  string
	head string
}

func newWatched(t *testing.T, change ...func(*Config)) *watched {
	t.Helper()
	dir := t.TempDir()
	ca, signer := keyPair(t, dir, "ca", nil, nil, 0)
	keyPair(t, dir, "evidence", ca, signer, x509.ExtKeyUsageServerAuth)
	keyPair(t, dir, "verifier", ca, signer, x509.ExtKeyUsageClientAuth)
	keyPair(t, dir, "colleague", ca, signer, x509.ExtKeyUsageClientAuth)
	keyPair(t, dir, "stranger", nil, nil, 0)
	file := func(name string) string { return filepath.Join(dir, name) }
	w := &watched{dir: dir, head: file("head.json")}
	w.reviewed = &reviewed{connected: newConnected(t, append([]func(*Config){func(c *Config) {
		c.CheckpointsRequired = true
		c.Verifier = &VerifierConfig{Address: "127.0.0.1:8443", Hosts: []string{"127.0.0.1"}, TLSCert: file("evidence.crt"), TLSKey: file("evidence.key"), ClientCA: file("ca.crt"), ClientName: "verifier"}
		if err := c.validate(); err != nil {
			t.Fatal(err)
		}
	}}, change...)...)}
	w.otto, w.rita = w.as("lab-operator"), w.as("lab-reviewer")
	if r := w.grant(w.otto, allowRead, reviewClose); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	w.listen()
	return w
}

// listen opens the evidence listener of the current process on a free port.
func (w *watched) listen() {
	w.t.Helper()
	l, s, err := w.app.evidenceServer()
	if err != nil {
		w.t.Fatal(err)
	}
	socket, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		w.t.Fatal(err)
	}
	host := socket.Addr().String()
	// The port is chosen here, so requests carry the configured host.
	s.Handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Host == host {
			r.Host = "127.0.0.1"
		}
		w.app.evidence.ServeHTTP(rw, r)
	})
	go func() { _ = s.ServeTLS(socket, l.TLSCert, l.TLSKey) }()
	w.t.Cleanup(func() { _ = s.Close() })
	w.url = "https://" + host
}

// check runs the independent job once over the whole ledger.
func (w *watched) check(first bool) (evidence.Report, error) {
	w.t.Helper()
	return w.verifier(first).run(w.t.Context(), true)
}

func (w *watched) verifier(first bool) *verifier {
	w.t.Helper()
	v, err := newVerifier(w.url, filepath.Join(w.dir, "ca.crt"), filepath.Join(w.dir, "verifier.crt"), filepath.Join(w.dir, "verifier.key"), w.head, first, []string{w.publicKey()})
	if err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *watched) verified(first bool) {
	w.t.Helper()
	if report, err := w.check(first); err != nil || report.Status != evidence.Verified {
		w.t.Fatalf("check: %+v %v", report, err)
	}
}

func (w *watched) dispatch() string {
	w.t.Helper()
	return w.otto.do("GET", "/api/v1/health", "").json["dispatch"].(map[string]any)["status"].(string)
}

// Nothing is dispatched until the ledger is confirmed, and never after a
// mismatch.
func TestCheckpoints(t *testing.T) {
	w := newWatched(t)
	want(t, w.call(getBody), 503, "awaiting_checkpoint")
	want(t, w.call(closeBody), 503, "awaiting_checkpoint")
	if n := w.calls(); n != 0 || w.dispatch() != "awaiting_checkpoint" {
		t.Errorf("%d calls stored, dispatch %s", n, w.dispatch())
	}
	if _, err := w.check(false); err == nil {
		t.Error("the first run needs an explicit start")
	}
	w.verified(true)
	if r := w.call(getBody); r.status != 200 || w.dispatch() != "open" {
		t.Fatalf("after a checkpoint: %d %s", r.status, r.body)
	}
	p := w.ask(closeBody)
	w.approve(p)
	if r := w.otto.do("GET", "/api/v1/calls/"+p.call, ""); r.json["verification"].(map[string]any)["status"] != "partial" {
		t.Errorf("before the next run: %v", r.json["verification"])
	}
	w.verified(false)
	w.verified(false) // Nothing new is fine as well.
	detail := w.otto.do("GET", "/api/v1/calls/"+p.call, "")
	if detail.json["verification"].(map[string]any)["status"] != "verified" || strings.Contains(detail.body, `"verified":false`) {
		t.Errorf("after the run: %s", detail.body)
	}
	if r := w.resume(p, closeBody); r.status != 200 {
		t.Fatalf("resume: %d %s", r.status, r.body)
	}
	w.verified(false)

	// Each start waits for a new report.
	w.start()
	w.listen()
	want(t, w.call(getBody), 503, "awaiting_checkpoint")
	w.verified(false)
	if r := w.call(getBody); r.status != 200 {
		t.Fatalf("after a restart: %d %s", r.status, r.body)
	}
	w.verified(false)

	if err := unfreeze(t.Context(), w.config); err == nil {
		t.Error("nothing was frozen")
	}
	// One changed event is found although the database accepted it.
	w.rewrite(`UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"completed"') WHERE seq = (SELECT max(seq) FROM aegis.events)`)
	w.call(closing("INC-1043", 3))
	w.rewrite(`UPDATE aegis.events SET payload = jsonb_set(payload, '{actor_id}', '"someone"') WHERE seq = (SELECT max(seq) FROM aegis.events)`)
	if report, _ := w.check(false); report.Status != evidence.Mismatch {
		t.Fatalf("the change was not found: %+v", report)
	}
	want(t, w.call(getBody), 503, "dispatch_frozen")
	if w.dispatch() != "frozen" || w.kinds("dispatch.frozen") != 1 {
		t.Errorf("dispatch %s, %d events", w.dispatch(), w.kinds("dispatch.frozen"))
	}
	if report, _ := w.check(false); report.Status != evidence.Mismatch || w.kinds("dispatch.frozen") != 1 {
		t.Error("a repeated mismatch is recorded again")
	}
	if err := unfreeze(t.Context(), w.config); err == nil {
		t.Error("dispatch was reopened without a confirmed ledger")
	}
	// A denial still works, so an outage of the verifier cannot hide requests.
	w.grant(w.otto, denyClose)
	want(t, w.call(closeBody), 403, "test_rule_0")
}

// A restored backup cannot revive a used grant.
func TestRestoredBackup(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	p := w.ask(closeBody)
	w.approve(p)
	w.verified(false)
	before := w.count(`SELECT max(seq) FROM aegis.events`)
	if r := w.resume(p, closeBody); r.status != 200 {
		t.Fatalf("resume: %d %s", r.status, r.body)
	}
	w.verified(false)
	// Restore the state from before the grant was used.
	w.rewrite(`DELETE FROM aegis.events WHERE seq > $1`, before)
	w.rewrite(`UPDATE aegis.audit_heads h SET seq = e.seq, tag = e.tag FROM aegis.events e WHERE e.seq = $1 AND e.tenant_id = h.tenant_id`, before)
	w.rewrite(`UPDATE aegis.approvals SET state = 'approved', version = 2, closed_at = NULL`)
	w.rewrite(`UPDATE aegis.calls SET state = 'approved', decision = 'require_approval', dispatched_at = NULL, completed_at = NULL, receipt_ref = NULL WHERE id = $1`, p.call)
	w.rewrite(`DELETE FROM aegis.checkpoints WHERE seq > $1`, before)
	w.start()
	w.listen()
	want(t, w.resume(p, closeBody), 503, "awaiting_checkpoint")
	if report, _ := w.check(false); report.Status != evidence.Mismatch {
		t.Fatalf("the restore was not found: %+v", report)
	}
	want(t, w.resume(p, closeBody), 503, "dispatch_frozen")
	if n := w.tickets.Stats().Closes; n != 1 {
		t.Errorf("%d closes", n)
	}
}

// Only the named verifier reaches the evidence listener.
func TestVerifierListener(t *testing.T) {
	w := newWatched(t)
	roots, err := pool(filepath.Join(w.dir, "ca.crt"))
	if err != nil {
		t.Fatal(err)
	}
	send := func(name, method, path, body string) (int, string) {
		t.Helper()
		cfg := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		if name != "" {
			pair, err := tls.LoadX509KeyPair(filepath.Join(w.dir, name+".crt"), filepath.Join(w.dir, name+".key"))
			if err != nil {
				t.Fatal(err)
			}
			cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &pair, nil }
		}
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true}, Timeout: 10 * time.Second}
		r, err := http.NewRequestWithContext(t.Context(), method, w.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		res, err := client.Do(r)
		if err != nil {
			return 0, ""
		}
		defer func() { _ = res.Body.Close() }()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data)
	}
	for name, status := range map[string]int{"": 0, "stranger": 0, "colleague": 403, "verifier": 200} {
		if got, _ := send(name, "GET", "/api/v1/evidence?after_seq=0", ""); got != status {
			t.Errorf("certificate %q: %d, want %d", name, got, status)
		}
	}
	zero := strings.Repeat("00", evidence.TagSize)
	for _, x := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/v1/evidence", "", 400}, {"GET", "/api/v1/evidence?after_seq=-1", "", 400}, {"GET", "/api/v1/evidence?after_seq=0&limit=9", "", 400},
		{"GET", "/api/v1/calls", "", 404}, {"GET", "/api/v1/session", "", 404}, {"DELETE", "/api/v1/evidence", "", 404},
		{"POST", "/api/v1/checkpoints", `{}`, 400}, {"POST", "/api/v1/checkpoints", `{"status":"verified","seq":"1","tag":"00"}`, 400},
		{"POST", "/api/v1/checkpoints", `{"status":"fine","seq":"1","tag":"` + zero + `"}`, 400},
	} {
		if got, body := send("verifier", x.method, x.path, x.body); got != x.status {
			t.Errorf("%s %s: %d %s", x.method, x.path, got, body)
		}
	}
	// The evidence routes do not exist for browsers.
	if r := w.otto.do("GET", "/api/v1/evidence?after_seq=0", ""); r.status != 404 {
		t.Errorf("a browser reached the evidence: %d", r.status)
	}
	w.verified(true)
	// A report that goes backward changes nothing. One that contradicts the
	// stored ledger closes dispatch.
	if got, body := send("verifier", "POST", "/api/v1/checkpoints", `{"status":"verified","seq":"0","tag":"`+zero+`"}`); got != 409 || !strings.Contains(body, "backward_report") {
		t.Errorf("backward: %d %s", got, body)
	}
	if w.dispatch() != "open" {
		t.Error("a backward report closed dispatch")
	}
	if got, body := send("verifier", "POST", "/api/v1/checkpoints", `{"status":"verified","seq":"9999","tag":"`+zero+`"}`); got != 409 || !strings.Contains(body, "ledger_mismatch") {
		t.Errorf("contradiction: %d %s", got, body)
	}
	if w.dispatch() != "frozen" {
		t.Error("a contradiction left dispatch open")
	}
	// The next confirmed run allows the owner to reopen it.
	w.verified(false)
	want(t, w.call(getBody), 503, "dispatch_frozen")
	if err := unfreeze(t.Context(), w.config); err != nil {
		t.Fatal(err)
	}
	if r := w.call(getBody); r.status != 200 || w.kinds("dispatch.unfrozen") != 1 {
		t.Errorf("after unfreezing: %d %s", r.status, r.body)
	}
}
