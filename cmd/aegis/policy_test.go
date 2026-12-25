package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

// roomy turns off the limits that would hide the ones under test.
func roomy(c *Config) {
	c.Limits.AgentPerSecond, c.Limits.AgentBurst = 1000, 1000
	c.Limits.AdmissionDeadlineMS = 5000
}

// rule is one rule of a policy/v2 document for the group triage on lab-tickets.
// Its reason follows from its ID. A fifth part holds the parameters.
func (c *connected) rule(id, kind, tool, effect string, params ...string) string {
	c.t.Helper()
	more := ""
	if len(params) > 0 {
		more = `,"params":` + params[0]
	}
	return fmt.Sprintf(`{"id":"%s","kind":"%s","agent_group":"triage","integration_id":"%s","tool":"%s","effect":"%s","reason":"%s"%s}`,
		id, kind, c.integrationID("lab-tickets"), tool, effect, strings.ReplaceAll(id, "-", "_"), more)
}

func (l *lab) integrationID(slug string) string {
	l.t.Helper()
	var id string
	if err := l.db.Admin(l.t).QueryRow(context.Background(), `SELECT id::text FROM aegis.integrations WHERE slug = $1 AND tenant_id = $2`, slug, l.config.TenantID).Scan(&id); err != nil {
		l.t.Fatal(err)
	}
	return id
}

// triage is a policy/v2 document. The named agents form the group triage.
func (c *connected) triage(agents string, rules ...string) string {
	c.t.Helper()
	var ids []string
	for slug := range strings.FieldsSeq(agents) {
		ids = append(ids, `"`+c.agentID(slug)+`"`)
	}
	return fmt.Sprintf(`{"schema":"policy/v2","id":"lab-policy","groups":{"triage":[%s]},"rules":[%s]}`, strings.Join(ids, ","), strings.Join(rules, ","))
}

// promised is the policy "this agent may read only these incidents, at most n an
// hour, and closing always needs review".
func (c *connected) promised(n int, more ...string) string {
	c.t.Helper()
	return c.triage("triage-bot", append([]string{
		c.rule("assigned-incidents", "conditional@1", "incident.get", "allow", `{"resource":{"in":["INC-1042","INC-1043"]}}`),
		c.rule("hourly-reads", "limit@1", "incident.get", "deny", fmt.Sprintf(`{"calls":%d,"per":"hour"}`, n)),
		c.rule("closing-reviewed", "exact", "incident.close", "require_approval"),
	}, more...)...)
}

func (c *connected) publish(b *browser, document string) reply {
	c.t.Helper()
	active := b.do("GET", "/api/v1/policies/active", "")
	return b.do("POST", "/api/v1/policies", `{"document":`+document+`}`, header("If-Match", `"`+active.json["etag"].(string)+`"`))
}

func (c *reviewed) publishes(document string) {
	c.t.Helper()
	if r := c.publish(c.otto, document); r.status != 201 {
		c.t.Fatalf("publish: %d %s", r.status, r.body)
	}
}

func getting(incident string) string { return strings.Replace(getBody, "INC-1042", incident, 1) }

// matched returns the stored rules of a call.
func (l *lab) matched(call string) string {
	l.t.Helper()
	var out []string
	if err := l.db.Admin(l.t).QueryRow(context.Background(), `SELECT matched_rules FROM aegis.calls WHERE id = $1`, call).Scan(&out); err != nil {
		l.t.Fatal(err)
	}
	return strings.Join(out, " ")
}

// hours moves every stored call into the past.
func (l *lab) hours(n int) {
	l.t.Helper()
	l.rewrite(`UPDATE aegis.calls SET created_at = created_at - $1 * interval '1 hour' - interval '1 minute'`, n)
}

// M2.5: "this agent may read only these incidents, at most 20 an hour, and
// closing always needs review".
func TestPolicyOfTheMilestone(t *testing.T) {
	c := newReviewed(t, roomy)
	c.publishes(c.promised(20))

	r := c.call(getting("INC-1044"))
	want(t, r, 403, "no_grant")
	if got := c.matched(r.json["call_id"].(string)); got != "" {
		t.Errorf("a denial that no rule caused names %q", got)
	}
	want(t, c.call(getting("INC-01042")), 403, "no_grant") // Another spelling is another object.
	for i := range 19 {
		want(t, c.call(getting([]string{"INC-1042", "INC-1043"}[i%2])), 200, "completed")
	}
	// Replays do not use up the limit.
	key := header("Idempotency-Key", uuid.New().String())
	first := c.call(getBody, key)
	want(t, first, 200, "completed")
	for range 5 {
		if r := c.call(getBody, key); r.status != 200 || r.json["replayed"] != true || r.json["call_id"] != first.json["call_id"] {
			t.Fatalf("replay: %d %s", r.status, r.body)
		}
	}
	sent := c.tickets.Stats().Requests
	r = c.call(getBody)
	want(t, r, 403, "hourly_reads")
	if got := c.matched(r.json["call_id"].(string)); got != "hourly-reads assigned-incidents" {
		t.Errorf("matched rules %q", got)
	}
	want(t, c.call(getting("INC-1044")), 403, "no_grant") // Denied anyway, so the limit is not the reason.
	if n := c.tickets.Stats().Requests; n != sent {
		t.Errorf("%d refused reads were sent", n-sent)
	}
	// The reads do not use up what closing may do.
	p := c.ask(closeBody)
	c.approve(p)
	want(t, c.resume(p, closeBody), 200, "completed")

	c.hours(1)
	want(t, c.call(getBody), 200, "completed")
	c.checkLedger()
}

// M2.5: parallel calls do not pass a limit together, whichever key they use.
func TestLimitUnderParallelCalls(t *testing.T) {
	c := newReviewed(t, roomy)
	c.publishes(c.promised(20))
	keys := make([]string, 60)
	for i := range keys {
		keys[i] = uuid.New().String()
	}
	replies := make([]reply, 2*len(keys))
	var wg sync.WaitGroup
	for i := range replies {
		wg.Go(func() {
			for range 400 {
				replies[i] = c.call(getBody, header("Idempotency-Key", keys[i%len(keys)]))
				if replies[i].status != 503 { // No free connection.
					return
				}
			}
		})
	}
	wg.Wait()
	allowed, calls := map[string]bool{}, map[string]string{}
	for i, r := range replies {
		id, _ := r.json["call_id"].(string)
		if known := calls[keys[i%len(keys)]]; id == "" || (known != "" && known != id) {
			t.Fatalf("%d %s", r.status, r.body)
		}
		calls[keys[i%len(keys)]] = id
		if r.json["decision"] == "allow" {
			allowed[id] = true
		} else {
			want(t, r, 403, "hourly_reads")
		}
	}
	if n := c.count(`SELECT count(*) FROM aegis.calls`); len(allowed) != 20 || n != len(keys) || c.tickets.Stats().Requests != 20 {
		t.Errorf("%d allowed, %d stored and %d sent", len(allowed), n, c.tickets.Stats().Requests)
	}
	c.checkLedger()
}

// M2.5: a reviewed call takes its place once, when it is asked for.
func TestLimitOnReviewedCalls(t *testing.T) {
	c := newReviewed(t, roomy)
	document := c.promised(20, c.rule("one-close", "limit@1", "incident.close", "deny", `{"calls":1,"per":"hour"}`))
	c.publishes(document)
	p := c.ask(closeBody)
	want(t, c.call(closing("INC-1043", 3)), 403, "one_close")
	c.approve(p)
	want(t, c.resume(p, closeBody), 200, "completed")
	want(t, c.resume(p, closeBody), 200, "completed")
	want(t, c.call(closing("INC-1043", 3)), 403, "one_close")

	// A review that the configuration ends gives its place back, because the
	// agent has to ask again. A rejected one does not.
	c.hours(1)
	q := c.ask(closing("INC-1043", 3))
	c.publishes(document)
	want(t, c.resume(q, closing("INC-1043", 3)), 409, "approval_invalidated")
	q = c.ask(closing("INC-1043", 3))
	if r := c.rita.vote(q.approval, "1", "reject", "not_needed"); r.status != 200 {
		t.Fatalf("vote: %d %s", r.status, r.body)
	}
	want(t, c.call(closing("INC-1043", 3)), 403, "one_close")
	c.checkLedger()
}

// M2.5: each agent and each tenant has its own count.
func TestLimitsAreSeparate(t *testing.T) {
	c := newReviewed(t, roomy)
	created := c.otto.do("POST", "/api/v1/agents", `{"name":"night-bot","owner_id":"`+c.personID("oona")+`"}`)
	if created.status != 201 {
		t.Fatalf("create: %d %s", created.status, created.body)
	}
	night := header("Authorization", "Bearer "+created.json["token"].(string))
	c.publishes(c.triage("triage-bot night-bot", c.rule("reads", "exact", "incident.get", "allow"), c.rule("two-reads", "limit@1", "incident.get", "deny", `{"calls":2,"per":"minute"}`)))
	for range 2 {
		want(t, c.call(getBody), 200, "completed")
	}
	want(t, c.call(getBody), 403, "two_reads")
	want(t, c.call(getBody, night), 200, "completed")
	// A member that leaves the group loses its access with the publication.
	c.publishes(c.triage("night-bot", c.rule("reads", "exact", "incident.get", "allow"), c.rule("two-reads", "limit@1", "incident.get", "deny", `{"calls":2,"per":"minute"}`)))
	want(t, c.call(getBody), 403, "no_grant")
	want(t, c.call(getBody, night), 200, "completed")
	want(t, c.call(getBody, night), 403, "two_reads")
	c.checkLedger()

	// The calls of the neighbour have the same agent, integration and tool, which
	// only a damaged database could hold. They still do not count here.
	theirs := c.neighbour()
	c.hours(1)
	c.rewrite(`INSERT INTO aegis.calls SELECT (jsonb_populate_record(c, jsonb_build_object('tenant_id', $1::text, 'id', gen_random_uuid(), 'created_at', clock_timestamp()))).*
		FROM aegis.calls c CROSS JOIN generate_series(1, 1) WHERE c.decision = 'allow'`, theirs.config.TenantID.String())
	want(t, c.call(getBody, night), 200, "completed")
}

// inquiry are arguments of which some are optional.
type inquiry struct {
	ID     *string `json:"case_id"`
	Level  *int    `json:"level"`
	Urgent *bool   `json:"urgent"`
}

func (q inquiry) Fields() map[string]any {
	out := map[string]any{"case_id": *q.ID}
	if q.Level != nil {
		out["level"] = *q.Level
	}
	if q.Urgent != nil {
		out["urgent"] = *q.Urgent
	}
	return out
}

func (q inquiry) Summary() map[string]any { return q.Fields() }

// inquires adds a read with optional arguments to the ticket connector. Its
// calls fail, because the connector sends nothing.
func (c *reviewed) inquires() {
	c.t.Helper()
	release := ticketsWith(append(tickets.Tools(), ports.Tool{
		Name: "case.get", Title: "Read case", Description: "Synthetic.", Effect: model.Read, MinimumDecision: model.Allow, Since: 2, ResourceField: "case_id",
		InputSchema:  []byte(`{"type":"object","additionalProperties":false,"required":["case_id"],"properties":{"case_id":{"type":"string"},"level":{"type":"integer"},"urgent":{"type":"boolean"}}}`),
		OutputSchema: []byte(`{"type":"object","properties":{"case_id":{"type":"string"}}}`),
		Decode: func(raw []byte) (model.Arguments, error) {
			var in inquiry
			if err := strict.Decode(raw, &in); err != nil {
				return nil, err
			}
			if in.ID == nil {
				return nil, strict.Fail(strict.InvalidValue)
			}
			return in, nil
		},
	}))
	release.Build = func([]byte) (spec.Exchange, error) { return mover{new([]string)}, nil }
	c.release(release)
	c.apply(`{"people":[],"integrations":` + ticketsIntegration + `}`)
}

// M2.5: a condition that a request does not answer never allows.
func TestUnclearConditionsDeny(t *testing.T) {
	c := newReviewed(t, roomy)
	c.inquires()
	ask := func(more string) string {
		r := c.call(`{"integration_id":"lab-tickets","tool":"case.get","arguments":{"case_id":"CASE-7"` + more + `}}`)
		if r.json["decision"] == "allow" {
			return "allow"
		}
		return r.json["reason"].(string) + " " + c.matched(r.json["call_id"].(string))
	}
	all := c.rule("all", "exact", "case.get", "allow")
	low := `{"arguments":{"level":{"at_most":3}}}`
	for _, x := range []struct {
		name, asked, want string
		rules             []string
	}{
		{"value given", `,"level":3`, "allow", []string{c.rule("low", "conditional@1", "case.get", "allow", low)}},
		{"other value given", `,"level":4`, "no_grant ", []string{c.rule("low", "conditional@1", "case.get", "allow", low)}},
		{"allow without the value", ``, "no_grant ", []string{c.rule("low", "conditional@1", "case.get", "allow", low)}},
		{"deny with the value", `,"level":4`, "allow", []string{all, c.rule("low", "conditional@1", "case.get", "deny", low)}},
		{"deny without the value", ``, "condition_unclear low all", []string{all, c.rule("low", "conditional@1", "case.get", "deny", low)}},
		{"review without the value", ``, "condition_unclear low all", []string{all, c.rule("low", "conditional@1", "case.get", "require_approval", low)}},
		{"certain denial", ``, "none none all", []string{all, c.rule("none", "exact", "case.get", "deny"), c.rule("low", "conditional@1", "case.get", "deny", low)}},
		{"one of two values", `,"urgent":true`, "condition_unclear low all", []string{all, c.rule("low", "conditional@1", "case.get", "deny", `{"arguments":{"level":{"at_most":3},"urgent":{"equals":true}}}`)}},
		{"other condition fails", `,"urgent":false`, "allow", []string{all, c.rule("low", "conditional@1", "case.get", "deny", `{"arguments":{"level":{"at_most":3},"urgent":{"equals":true}}}`)}},
	} {
		c.publishes(c.triage("triage-bot", x.rules...))
		if got := ask(x.asked); got != x.want {
			t.Errorf("%s: %s, want %s", x.name, got, x.want)
		}
	}
	c.checkLedger()
}

// M2.5: discovery shows a tool that some request may use and says nothing about
// conditions and limits.
func TestDiscoveryWithConditions(t *testing.T) {
	p := newProtocol(t, roomy)
	listed := func() bool {
		t.Helper()
		r := p.post(p.token(), "tools/list", rpc("tools/list", ""))
		if r.status != 200 || strings.Contains(r.body, "INC-1043") || strings.Contains(r.body, "hourly") {
			t.Fatalf("list: %d %s", r.status, r.body)
		}
		return strings.Contains(r.body, `"name":"incident.get"`)
	}
	before := p.post(p.token(), "tools/list", rpc("tools/list", "")).body
	if r := p.publish(p.otto, p.promised(1)); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	if after := p.post(p.token(), "tools/list", rpc("tools/list", "")).body; !listed() || after != before {
		t.Errorf("a condition changes the description:\n%s\n%s", before, after)
	}
	if r := p.read(p.token()); r.status != 200 || at(r, "result", "isError") == true {
		t.Fatalf("read: %d %s", r.status, r.body)
	}
	if got := refusedTool(t, p.read(p.token())); got != "hourly_reads" {
		t.Errorf("refused with %s", got)
	}
	if !listed() {
		t.Error("a used limit hides the tool")
	}
	if r := p.publish(p.otto, p.promised(1, p.rule("reads-reviewed", "exact", "incident.get", "require_approval"))); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	if listed() {
		t.Error("a tool is listed although every request needs a review")
	}
}

// M2.5: a document at every bound can be published and evaluated.
func TestLargestPolicy(t *testing.T) {
	c := newReviewed(t, roomy)
	rules := []string{}
	for i := range 100 {
		rules = append(rules, c.rule(fmt.Sprintf("rule-%d", i), "conditional@1", []string{"incident.get", "incident.close"}[i%2], "require_approval", `{"arguments":{"incident_id":{"in":["INC-1042","INC-7"]}}}`))
	}
	document := c.triage("triage-bot", rules...)
	pretty := strings.ReplaceAll(document, `,"`, ",\n"+strings.Repeat(" ", 100)+`"`)
	if len(pretty) < 64<<10 || len(pretty) > 256<<10 {
		t.Fatalf("%d bytes do not test the limit of the body", len(pretty))
	}
	c.publishes(pretty)
	c.ask(closeBody)
	if r := c.publish(c.otto, pretty+strings.Repeat(" ", 256<<10)); r.status != 413 {
		t.Errorf("too large: %d %s", r.status, r.body)
	}
	if r := c.publish(c.otto, c.triage("triage-bot", append(slices.Clone(rules), rules...)...)); r.status != 422 || !strings.Contains(r.body, "duplicate_rule_id") {
		t.Errorf("repeated rules: %d %.300s", r.status, r.body)
	}
}
