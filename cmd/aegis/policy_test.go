package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy"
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

// M2.5: a limit counts one tool of one integration within one window, and a
// review that nobody decided keeps its place.
func TestWhatALimitCounts(t *testing.T) {
	c := newReviewed(t, roomy)
	second := strings.NewReplacer(`"lab-tickets"`, `"more-tickets"`, "Lab ticket service", "More tickets").Replace(ticketsIntegration)
	c.apply(`{"people":[],"integrations":` + second + `}`)
	elsewhere := func(rule string) string {
		return strings.Replace(rule, c.integrationID("lab-tickets"), c.integrationID("more-tickets"), 1)
	}
	limit := func(tool, per string, n int) string {
		return c.rule(strings.ReplaceAll(tool, ".", "-")+"-"+per, "limit@1", tool, "deny", fmt.Sprintf(`{"calls":%d,"per":"%s"}`, n, per))
	}
	document := c.triage("triage-bot",
		c.rule("reads", "exact", "incident.get", "allow"), limit("incident.get", "minute", 2), limit("incident.get", "hour", 3),
		c.rule("closes", "exact", "incident.close", "require_approval"), limit("incident.close", "minute", 1), limit("incident.close", "hour", 2),
		elsewhere(c.rule("other-reads", "exact", "incident.get", "allow")), elsewhere(c.rule("other-limit", "limit@1", "incident.get", "deny", `{"calls":1,"per":"hour"}`)))
	c.publishes(document)
	stored := map[string]string{}
	keep := func(r reply, status int, reason string) {
		t.Helper()
		want(t, r, status, reason)
		stored[r.json["call_id"].(string)] = map[int]string{200: "allow", 202: "require_approval", 403: "deny " + reason}[status]
	}
	later := func() { // One minute has gone by for everything that is stored.
		c.rewrite(`UPDATE aegis.calls SET created_at = created_at - $1 * interval '61 seconds'`, 1)
		c.rewrite(`UPDATE aegis.approvals SET created_at = created_at - $1 * interval '61 seconds', expires_at = expires_at - interval '61 seconds', closed_at = closed_at - interval '61 seconds'`, 1)
	}
	other := strings.Replace(getBody, "lab-tickets", "more-tickets", 1)

	keep(c.call(getBody), 200, "completed")
	keep(c.call(getBody), 200, "completed")
	keep(c.call(getBody), 403, "incident_get_minute")
	keep(c.call(other), 200, "completed")
	keep(c.call(other), 403, "other_limit")
	keep(c.call(closeBody), 202, "approval_required") // Nobody decides this one.
	keep(c.call(closing("INC-1043", 3)), 403, "incident_close_minute")
	later()
	keep(c.call(getBody), 200, "completed")
	keep(c.call(getBody), 403, "incident_get_hour")
	c.rewrite(`UPDATE aegis.approvals SET created_at = created_at - $1 * interval '6 minutes', expires_at = expires_at - interval '6 minutes'`, 1)
	if err := c.app.core.SweepReviews(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := c.count(`SELECT count(*) FROM aegis.calls WHERE state = 'expired'`); n != 1 {
		t.Fatalf("%d expired reviews", n)
	}
	keep(c.call(closing("INC-1043", 3)), 202, "approval_required")
	later()
	keep(c.call(closing("INC-1042", 3)), 403, "incident_close_hour")
	// The next publication ends the open review, which gives its place back. For
	// the calls before it nothing changes.
	c.publishes(strings.Replace(document, `"lab-policy"`, `"next-policy"`, 1))
	if err := c.app.core.SweepReviews(t.Context()); err != nil {
		t.Fatal(err)
	}
	keep(c.call(closing("INC-1043", 3)), 202, "approval_required")
	keep(c.call(closing("INC-1042", 3)), 403, "incident_close_hour")

	r := c.try("dry-run", c.triage("triage-bot"))
	if got, want := examined(r), "triage-bot lab-tickets incident.close 6 all, triage-bot lab-tickets incident.get 5 all, triage-bot more-tickets incident.get 2 all"; got != want {
		t.Errorf("examined %s, want %s", got, want)
	}
	differ := map[string]string{}
	for _, v := range r.json["calls"].([]any) {
		x := reply{json: v.(map[string]any)}
		differ[x.json["call_id"].(string)] = fmt.Sprint(at(x, "before", "decision"))
	}
	for id, decided := range stored {
		if got := differ[id]; (strings.HasPrefix(decided, "deny") && got != "") || (!strings.HasPrefix(decided, "deny") && got != decided) {
			t.Errorf("%s was decided %q, the dry run says %q", id, decided, got)
		}
	}
	// Under a draft that grants everything without a limit, each denial by one of
	// them shows its reason.
	r = c.try("dry-run", c.triage("triage-bot", c.rule("reads", "exact", "incident.get", "allow"), c.rule("closes", "exact", "incident.close", "require_approval"), elsewhere(c.rule("other-reads", "exact", "incident.get", "allow"))))
	wider := 0
	for _, v := range r.json["calls"].([]any) {
		x := reply{json: v.(map[string]any)}
		wider++
		if got := fmt.Sprint(at(x, "before", "decision"), " ", at(x, "before", "reason")); got != stored[x.json["call_id"].(string)] {
			t.Errorf("%s was decided %q, the dry run says %q", x.json["call_id"], stored[x.json["call_id"].(string)], got)
		}
	}
	if wider != 6 {
		t.Errorf("%d denials by a limit, want 6: %s", wider, r.body)
	}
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
	c.rewrite(`INSERT INTO aegis.calls SELECT r.* FROM aegis.calls c
		CROSS JOIN LATERAL jsonb_populate_record(c, jsonb_build_object('tenant_id', $1::text, 'id', gen_random_uuid(), 'created_at', clock_timestamp())) r WHERE c.decision = 'allow'`, theirs.config.TenantID.String())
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
		{"a limit beside it", ``, "condition_unclear low all", []string{all, c.rule("low", "conditional@1", "case.get", "deny", low), c.rule("a-limit", "limit@1", "case.get", "deny", `{"calls":1,"per":"hour"}`)}},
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

// numbered repeats a value n times with the numbers after its own.
func numbered(value string, n int) string {
	out := strings.Builder{}
	for i := range n {
		out.WriteString(strings.Replace(value, "900000", strconv.Itoa(900_000+i), 1))
	}
	return out.String()
}

// M2.5: a document at the bounds for its size and for the number of rules can be
// compared, tried, published and evaluated within the normal deadline.
func TestLargestPolicy(t *testing.T) {
	c := newReviewed(t, func(c *Config) { c.Limits.AgentPerSecond, c.Limits.AgentBurst = 1000, 1000 })
	want(t, c.call(getBody), 200, "completed")
	// Each rule can list more values, which fill the document to the byte.
	closes := c.rule("closes", "exact", "incident.close", "require_approval")
	listed := map[int]string{}
	for i, tool := range []string{"incident.get", "incident.close"} {
		listed[i] = c.rule("rule-N", "conditional@1", tool, "require_approval", `{"arguments":{"incident_id":{"in":["INC-1"]}}}`)
	}
	empty := c.triage("triage-bot")
	document := func(rules, padding int) string {
		const value = `,"INC-900000"`
		out := []string{}
		for i := range rules - 1 {
			more := min(padding/len(value), 49)
			padding -= more * len(value)
			out = append(out, strings.NewReplacer("rule-N", fmt.Sprintf("rule-%d", i), "rule_N", fmt.Sprintf("rule_%d", i), `"INC-1"`, fmt.Sprintf(`"INC-%d"%s`, i+1, numbered(value, more))).Replace(listed[i%2]))
		}
		return strings.NewReplacer(`"lab-policy"`, `"lab-policy`+strings.Repeat("x", padding)+`"`, `"rules":[]`, `"rules":[`+strings.Join(append(out, closes), ",")+`]`).Replace(empty)
	}
	padding := policy.MaxBytes - len(document(200, 0))
	if padding < 0 {
		t.Fatalf("%d bytes are left to the bound", padding)
	}
	largest := document(200, padding)
	pretty := strings.ReplaceAll(largest, `,"`, ",\n"+strings.Repeat(" ", 40)+`"`)
	if len(largest) != policy.MaxBytes || len(pretty) < 2*policy.MaxBytes || len(pretty) > 4*policy.MaxBytes-20 {
		t.Fatalf("%d and %d bytes do not test the bounds", len(largest), len(pretty))
	}
	for _, x := range []struct{ name, document, problem string }{
		{"one byte more", document(200, padding+1), `{"path":"document","code":"too_large"}`},
		{"one rule more", document(201, 0), `{"path":"rules","code":"invalid_value"}`},
	} {
		if r := c.publish(c.otto, x.document); r.status != 422 || !strings.Contains(r.body, x.problem) {
			t.Errorf("%s: %.300s", x.name, r.body)
		}
	}
	if r := c.try("preview", pretty); r.json["valid"] != true || len(r.json["changes"].([]any)) == 0 {
		t.Errorf("preview: %.300s", r.body)
	}
	if r := c.try("dry-run", pretty); r.json["stricter"] != 1.0 {
		t.Errorf("dry run: %.300s", r.body)
	}
	c.publishes(pretty)
	for range 20 {
		want(t, c.call(getBody), 403, "no_grant")
	}
	p := c.ask(closeBody)
	c.approve(p)
	want(t, c.resume(p, closeBody), 200, "completed")
	if r := c.publish(c.otto, largest+strings.Repeat(" ", 4*policy.MaxBytes)); r.status != 413 {
		t.Errorf("too large: %d %s", r.status, r.body)
	}
}

// M2.5: a call whose admission got no answer counts once if it was stored, and
// not at all otherwise.
func TestLimitAfterInterruptedCommit(t *testing.T) {
	for name, x := range map[string]struct {
		how           func(*severed)
		status        int
		reason, other string
	}{
		"stored":     {lost, 502, "dispatch_expired", "one_read"},
		"not stored": {func(s *severed) { s.hangUp(); _ = s.server.Close() }, 200, "completed", "one_read"},
	} {
		t.Run(name, func(t *testing.T) {
			c, cut := withCutter(t, roomy)
			c.publishes(c.triage("triage-bot", c.rule("reads", "exact", "incident.get", "allow"), c.rule("one-read", "limit@1", "incident.get", "deny", `{"calls":1,"per":"hour"}`)))
			key := header("Idempotency-Key", uuid.New().String())
			done := cut.cut(x.how)
			want(t, c.call(getBody, key), 503, "storage_unavailable")
			finished(t, done)
			want(t, c.call(getBody, key), x.status, x.reason)
			want(t, c.call(getBody, key), x.status, x.reason)
			want(t, c.call(getBody), 403, x.other)
			if n := c.calls(); n != 2 {
				t.Errorf("%d calls are stored", n)
			}
			c.checkLedger()
		})
	}
}

// M2.5: a limit counts what was allowed before the process ended, also a call
// whose outcome was never stored.
func TestLimitAfterCrash(t *testing.T) {
	c := newReviewed(t, roomy)
	c.publishes(c.promised(2))
	want(t, c.call(getBody), 200, "completed")
	key := header("Idempotency-Key", uuid.New().String())
	c.exec(`ALTER TABLE aegis.events ADD CONSTRAINT broken CHECK (kind <> 'call.succeeded') NOT VALID`)
	if r := c.call(getting("INC-1043"), key); r.status != 503 || r.json["state"] != "dispatching" {
		t.Fatalf("unrecorded outcome: %d %s", r.status, r.body)
	}
	c.app.close()
	c.exec(`ALTER TABLE aegis.events DROP CONSTRAINT broken`)
	c.start()
	want(t, c.call(getBody), 403, "hourly_reads")
	if err := c.app.core.Sweep(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if r := c.call(getting("INC-1043"), key); r.json["replayed"] != true || r.json["state"] != "abandoned" {
		t.Errorf("repeated: %d %s", r.status, r.body)
	}
	want(t, c.call(getBody), 403, "hourly_reads")
	if n := c.tickets.Stats().Requests; n != 2 {
		t.Errorf("%d requests were sent", n)
	}
	c.checkLedger()
}

// M2.5: counting stays within the normal deadline if the agent made as many
// calls in the last hour as its rate allows.
func TestLimitInALongHistory(t *testing.T) {
	c := newReviewed(t, func(c *Config) { c.Limits.AgentPerSecond, c.Limits.AgentBurst = 1000, 1000 })
	c.publishes(c.promised(1000))
	want(t, c.call(getBody), 200, "completed")
	// 900 permitted calls and then denials, ten calls a second.
	c.rewrite(`INSERT INTO aegis.calls SELECT r.* FROM aegis.calls c CROSS JOIN generate_series(1, 36000) n CROSS JOIN LATERAL jsonb_populate_record(c, jsonb_build_object(
		'id', gen_random_uuid(), 'retry_digest', '\x' || encode(sha256(n::text::bytea), 'hex'), 'created_at', clock_timestamp() - n * interval '0.1 second', 'decision', CASE WHEN n <= 900 THEN 'allow' ELSE 'deny' END, 'state', CASE WHEN n <= 900 THEN 'succeeded' ELSE 'denied' END,
		'dispatched_at', CASE WHEN n <= 900 THEN clock_timestamp() END)) r WHERE $1`, true)
	for range 99 {
		want(t, c.call(getBody), 200, "completed")
	}
	want(t, c.call(getBody), 403, "hourly_reads")
	begin := time.Now()
	if r := c.try("dry-run", c.promised(500)); r.json["same"] != 1.0 || r.json["stricter"] != 199.0 {
		t.Errorf("dry run: %.300s", r.body)
	}
	if took := time.Since(begin); took > 2*time.Second {
		t.Errorf("the dry run took %v", took)
	}
}

// try sends a candidate to the preview or the dry run.
func (c *reviewed) try(what, document string) reply {
	c.t.Helper()
	r := c.otto.do("POST", "/api/v1/policies/"+what, `{"document":`+document+`}`)
	if r.status != 200 {
		c.t.Fatalf("%s: %d %s", what, r.status, r.body)
	}
	return r
}

// inShort are the changes of a preview, each in one line.
func inShort(r reply) []string {
	out := []string{}
	for _, v := range r.json["changes"].([]any) {
		c := v.(map[string]any)
		example := "not compared"
		if e, ok := c["example"].(map[string]any); ok {
			example = fmt.Sprint(e["arguments"], e["other"], e["absent"], e["calls"])
			if alike, _ := e["alike"].(map[string]any); len(alike) > 0 {
				example += fmt.Sprint(e["alike"])
			}
		}
		if c["more"] == true {
			example += " and more"
		}
		out = append(out, fmt.Sprint(c["agent"], " ", c["tool"], " ", at(reply{json: c}, "before", "decision"), " to ", at(reply{json: c}, "after", "decision"), " ", example, " ", c["widens"]))
	}
	return out
}

// M2.5: the preview names every way in which some request is decided
// differently, and an example for each.
func TestPreviewOfConditions(t *testing.T) {
	c := newReviewed(t, roomy)
	c.publishes(c.promised(20))
	list := func(ids string) string {
		return c.rule("assigned-incidents", "conditional@1", "incident.get", "allow", `{"resource":{"in":[`+ids+`]}}`)
	}
	limit := func(n int) string {
		return c.rule("hourly-reads", "limit@1", "incident.get", "deny", fmt.Sprintf(`{"calls":%d,"per":"hour"}`, n))
	}
	closes := c.rule("closing-reviewed", "exact", "incident.close", "require_approval")
	for _, x := range []struct {
		name, document string
		want           []string
	}{
		{"the same", c.promised(20), nil},
		{"one more incident", c.triage("triage-bot", list(`"INC-1042","INC-1043","INC-1044"`), limit(20), closes),
			[]string{"triage-bot incident.get deny to allow map[incident_id:INC-1044] [] [] map[hour:0] true"}},
		{"another incident", c.triage("triage-bot", list(`"INC-1042","INC-1044"`), limit(20), closes),
			[]string{"triage-bot incident.get deny to allow map[incident_id:INC-1044] [] [] map[hour:0] true", "triage-bot incident.get allow to deny map[incident_id:INC-1043] [] [] map[hour:0] false"}},
		{"higher limit", c.promised(21), []string{"triage-bot incident.get deny to allow map[incident_id:INC-1042] [] [] map[hour:20]map[incident_id:1] true"}},
		{"no conditions", c.triage("triage-bot", c.rule("reads", "exact", "incident.get", "allow"), limit(20), closes),
			[]string{"triage-bot incident.get deny to allow map[] [incident_id] [] map[hour:0] true"}},
		{"close without a review", c.triage("triage-bot", list(`"INC-1042","INC-1043"`), limit(20)),
			[]string{"triage-bot incident.close require_approval to deny map[] [] [] map[] false"}},
	} {
		if got := inShort(c.try("preview", x.document)); !slices.Equal(got, x.want) {
			t.Errorf("%s: %q, want %q", x.name, got, x.want)
		}
	}
	// The digest is that of the published revision, whatever the spelling was.
	spelled := strings.Replace(c.promised(20), `"calls":20`, "\n\"calls\" : 20", 1)
	active := c.otto.do("GET", "/api/v1/policies/active", "")
	if r := c.try("preview", spelled); r.json["digest"] != active.json["digest"] || r.json["valid"] != true {
		t.Errorf("digest %v, want %v", r.json["digest"], active.json["digest"])
	}
	if r := c.try("preview", strings.Replace(spelled, "INC-1043", "INC1043", 1)); r.json["digest"] != nil || !strings.Contains(r.body, `"path":"rules[0].params.resource","code":"impossible_value"`) {
		t.Errorf("a typing error: %s", r.body)
	}
	// The agent page shows the most that a request may get and that others get less.
	for _, v := range c.otto.do("GET", "/api/v1/agents/"+c.agentID("triage-bot"), "").json["access"].([]any) {
		a := v.(map[string]any)
		want := map[any]string{"incident.get": "allow assigned-incidents true", "incident.close": "require_approval closing-reviewed false"}[a["tool"]]
		if got := fmt.Sprint(at(reply{json: a}, "verdict", "decision"), " ", at(reply{json: a}, "verdict", "rule"), " ", a["depends_on_request"]); a["integration"] == "lab-tickets" && got != want {
			t.Errorf("%s: %s, want %s", a["tool"], got, want)
		}
	}
}

// examined says which calls a dry run decided again, and whether older ones are
// left.
func examined(r reply) string {
	var out []string
	for _, v := range r.json["examined"].([]any) {
		a := v.(map[string]any)
		line := fmt.Sprint(a["agent"], " ", a["integration"], " ", a["tool"], " ", a["calls"], map[any]string{true: " older left", false: " all"}[a["older"]])
		if (a["calls"] == 0.0) != (a["since"] == nil) {
			line += fmt.Sprint(" since ", a["since"])
		}
		out = append(out, line)
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// M2.5: a dry run repeats what the policy decided about stored calls, names what
// a draft would change, and leaves everything as it is.
func TestDryRun(t *testing.T) {
	c := newReviewed(t, roomy)
	old := c.rule("old-versions", "conditional@1", "incident.close", "deny", `{"arguments":{"expected_version":{"at_most":2}}}`)
	document := c.promised(2, old)
	c.publishes(document)
	stored := map[string]string{} // What the policy decided about each call.
	keep := func(decision string, r reply) {
		t.Helper()
		id, _ := r.json["call_id"].(string)
		if id == "" {
			t.Fatalf("%d %s", r.status, r.body)
		}
		stored[id] = decision
	}
	keep("allow assigned_incidents", c.call(getBody))
	keep("deny no_grant", c.call(getting("INC-1044")))
	keep("allow assigned_incidents", c.call(getting("INC-1043")))
	keep("deny hourly_reads", c.call(getBody))
	p := c.ask(closeBody)
	c.approve(p)
	keep("require_approval closing_reviewed", c.resume(p, closeBody))
	keep("deny old_versions", c.call(closing("INC-1043", 2)))
	for id, want := range stored {
		if r := c.status(id); strings.HasPrefix(want, "deny") && r.json["reason"] != strings.Fields(want)[1] {
			t.Fatalf("%s: %s, want %s", id, r.body, want)
		}
	}

	state := func() string {
		return fmt.Sprint(c.count(`SELECT count(*) FROM aegis.events`), c.count(`SELECT count(*) FROM aegis.calls`), c.count(`SELECT generation FROM aegis.tenants`),
			c.count(`SELECT active_policy_revision FROM aegis.tenants`), c.tickets.Stats().Requests)
	}
	run := func(document string) (reply, map[string]string) {
		t.Helper()
		before := state()
		r := c.try("dry-run", document)
		if after := state(); after != before {
			t.Fatalf("a dry run changed something: %s, then %s", before, after)
		}
		out := map[string]string{}
		for _, v := range r.json["calls"].([]any) {
			x := reply{json: v.(map[string]any)}
			out[x.json["call_id"].(string)] = fmt.Sprint(at(x, "before", "decision"), " ", at(x, "before", "reason"), " to ", at(x, "after", "decision"), " ", at(x, "after", "reason"))
		}
		return r, out
	}
	numbers := func(r reply) string {
		return fmt.Sprint(r.json["same"], r.json["stricter"], r.json["wider"], r.json["omitted"])
	}

	// The active policy decides every call again as it did.
	r, changed := run(c.triage("triage-bot"))
	if len(changed) != 3 || numbers(r) != "3 3 0 0" {
		t.Errorf("%s: %s", numbers(r), r.body)
	}
	for id, got := range changed {
		if want := stored[id] + " to deny no_grant"; got != want {
			t.Errorf("%s: %s, want %s", id, got, want)
		}
	}
	if got, want := examined(r), "triage-bot lab-tickets incident.close 2 all, triage-bot lab-tickets incident.get 4 all"; got != want {
		t.Errorf("examined %s, want %s", got, want)
	}
	// So does a draft with the same rules, although the active policy grants
	// nothing any more.
	c.publishes(c.triage("triage-bot"))
	r, changed = run(document)
	if len(changed) != 3 || numbers(r) != "3 0 3 0" {
		t.Errorf("%s: %s", numbers(r), r.body)
	}
	for id, got := range changed {
		if want := "deny no_grant to " + stored[id]; got != want {
			t.Errorf("%s: %s, want %s", id, got, want)
		}
	}
	// The close shows that a person allowed it.
	for _, v := range r.json["calls"].([]any) {
		if x := v.(map[string]any); (x["call_id"] == p.call) != (x["approval_id"] == p.approval) || x["state"] != "succeeded" {
			t.Errorf("%v", x)
		}
	}
	// A draft that changes nothing examines nothing, and a bad one says why.
	if r, _ = run(c.triage("")); examined(r) != "" || r.json["valid"] != true {
		t.Errorf("no change: %s", r.body)
	}
	if r, _ = run(strings.Replace(document, `"INC-1043"`, `"INC1043"`, 1)); r.json["valid"] != false || !strings.Contains(r.body, `"rules[0].params.resource"`) {
		t.Errorf("a bad draft: %s", r.body)
	}
	c.checkLedger()
}

// M2.5: a dry run lists 100 calls and counts the others. It never reads the calls
// of another tenant.
func TestDryRunIsBounded(t *testing.T) {
	c := newReviewed(t, roomy)
	c.ask(closeBody)
	want(t, c.call(getBody), 200, "completed")
	theirs := c.neighbour()
	reads := 0
	// The reads fill the time between the close and the newest read.
	copies := func(tenant uuid.UUID, n int) {
		c.rewrite(`INSERT INTO aegis.calls SELECT r.* FROM aegis.calls c
			CROSS JOIN generate_series($3::int + 1, $3::int + $4::int) n CROSS JOIN LATERAL jsonb_populate_record(c, jsonb_build_object(
			'tenant_id', $1::text, 'id', gen_random_uuid(), 'retry_digest', '\x' || encode(sha256(n::text::bytea), 'hex'), 'created_at', c.created_at - n * interval '0.01 second')) r
			WHERE c.id = (SELECT id FROM aegis.calls WHERE tenant_id = $2 AND tool = 'incident.get' ORDER BY created_at DESC LIMIT 1)`,
			tenant.String(), c.config.TenantID, reads, n)
		reads += n
	}
	c.rewrite(`UPDATE aegis.calls SET created_at = created_at - interval '1 day' WHERE tool = 'incident.close' AND $1`, true)
	copies(theirs.config.TenantID, 50)
	reads = 0
	copies(c.config.TenantID, 149)
	onlyReviews, nothing := c.triage("triage-bot", c.rule("closing-reviewed", "exact", "incident.close", "require_approval")), c.triage("triage-bot")
	for _, x := range []struct {
		name, document  string
		more            int
		counted, looked string
	}{
		{"fewer than the bound", onlyReviews, 0, "0 150 0 50 100", "triage-bot lab-tickets incident.get 150 all"},
		{"more reads than the bound, and an older close", nothing, 150, "0 201 0 101 100", "triage-bot lab-tickets incident.close 1 all, triage-bot lab-tickets incident.get 200 older left"},
		{"as far as it looks", nothing, 19_699, "0 201 0 101 100", "triage-bot lab-tickets incident.close 1 all, triage-bot lab-tickets incident.get 200 older left"},
		{"farther than it looks", nothing, 1, "0 200 0 100 100", "triage-bot lab-tickets incident.close 0 older left, triage-bot lab-tickets incident.get 200 older left"},
	} {
		copies(c.config.TenantID, x.more)
		r := c.try("dry-run", x.document)
		if got := fmt.Sprint(r.json["same"], r.json["stricter"], r.json["wider"], r.json["omitted"], len(r.json["calls"].([]any))); got != x.counted {
			t.Errorf("%s: %s, want %s", x.name, got, x.counted)
		}
		if got := examined(r); got != x.looked {
			t.Errorf("%s: %s, want %s", x.name, got, x.looked)
		}
	}
}

// M2.5: a dry run sees one moment, although calls arrive and reviews end while it
// reads. Waiting ones leave connections to everybody else.
func TestDryRunSeesOneMoment(t *testing.T) {
	c := newReviewed(t, roomy)
	closes := c.rule("closes", "exact", "incident.close", "require_approval")
	draft := c.triage("triage-bot", closes, c.rule("two-closes", "limit@1", "incident.close", "deny", `{"calls":2,"per":"hour"}`))
	c.publishes(c.triage("triage-bot", closes, c.rule("reads", "exact", "incident.get", "allow")))
	want(t, c.call(getBody), 200, "completed")
	const another = `INSERT INTO aegis.calls SELECT r.* FROM aegis.calls c CROSS JOIN generate_series(1, $1::int) n
		CROSS JOIN LATERAL jsonb_populate_record(c, jsonb_build_object('id', gen_random_uuid(), 'retry_digest', '\x' || encode(sha256((random() || n::text)::bytea), 'hex'), 'created_at', clock_timestamp())) r
		WHERE c.id = (SELECT id FROM aegis.calls WHERE tool = 'incident.get' ORDER BY created_at LIMIT 1)`
	c.rewrite(another, 199)
	first := c.ask(closeBody)
	c.ask(closing("INC-1043", 3))
	c.publishes(c.triage("triage-bot", closes)) // The next sweep ends both reviews.
	c.publishes(c.triage("triage-bot", closes, c.rule("reads", "exact", "incident.get", "allow")))

	tx, err := c.db.Admin(t).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	change := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	change(`LOCK TABLE aegis.approvals IN ACCESS EXCLUSIVE MODE`)
	const waiting = 4
	answers := make(chan reply, waiting)
	for range waiting {
		go func() { answers <- c.otto.do("POST", "/api/v1/policies/dry-run", `{"document":`+draft+`}`) }()
	}
	c.waiting(1)
	if r := c.otto.do("GET", "/api/v1/agents", ""); r.status != 200 {
		t.Errorf("beside %d dry runs: %d %s", waiting, r.status, r.body)
	}
	change(`UPDATE aegis.approvals SET state = 'invalidated', version = version + 1, closed_at = clock_timestamp() WHERE call_id = $1`, first.call)
	change(`UPDATE aegis.calls SET state = 'invalidated', reason = 'approval_invalidated', completed_at = clock_timestamp() WHERE id = $1`, first.call)
	change(`ALTER TABLE aegis.calls DISABLE TRIGGER USER`)
	change(another, 1)
	change(`ALTER TABLE aegis.calls ENABLE TRIGGER USER`)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The first one began before the change. Its last call and its first review
	// are as they were then. The others see the change, or gave up waiting.
	const then = "2 200 0 triage-bot lab-tickets incident.close 2 all, triage-bot lab-tickets incident.get 200 all"
	const now = "2 200 0 triage-bot lab-tickets incident.close 2 all, triage-bot lab-tickets incident.get 200 older left"
	short := func(r reply) string {
		if r.status != 200 {
			return fmt.Sprint(r.status, " ", r.json["reason"])
		}
		return fmt.Sprint(r.json["same"], r.json["stricter"], r.json["wider"], " ", examined(r))
	}
	seen := map[string]int{}
	for range waiting {
		seen[short(<-answers)]++
	}
	if seen[then] != 1 || seen[now]+seen["503 overloaded"] != waiting-1 {
		t.Errorf("%v", seen)
	}
	if got := short(c.try("dry-run", draft)); got != now {
		t.Errorf("after the change: %s, want %s", got, now)
	}
}

// M2.5: nobody waits for a review over MCP, so a dry run shows such a call as
// denied, as the gateway decides it.
func TestDryRunOfProtocolCall(t *testing.T) {
	p := newProtocol(t)
	p.settle()
	if r := p.grant(p.otto, allowRead); r.status != 201 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if r := p.read(p.token()); r.status != 200 || at(r, "result", "isError") == true {
		t.Fatalf("%d %s", r.status, r.body)
	}
	draft := fmt.Sprintf(`{"document":{"schema":"policy/v2","id":"draft","rules":[{"id":"reads","kind":"exact","agent_id":"%s","integration_id":"%s","tool":"incident.get","effect":"require_approval","reason":"needs_review"}]}}`,
		p.agentID("triage-bot"), p.integrationID("lab-tickets"))
	r := p.otto.do("POST", "/api/v1/policies/dry-run", draft)
	calls, _ := r.json["calls"].([]any)
	if r.status != 200 || len(calls) != 1 || at(reply{json: calls[0].(map[string]any)}, "after", "decision") != "deny" ||
		at(reply{json: calls[0].(map[string]any)}, "after", "reason") != "review_unsupported" {
		t.Errorf("%d %s", r.status, r.body)
	}
}

// again shows what a stored revision would change, or publishes it offline.
func (c *reviewed) again(revision, replaces, publisher string) (string, error) {
	lines, err := publishAgain(c.t.Context(), c.config, publication{revision, replaces, publisher})
	return strings.Join(lines, "\n"), err
}

// active returns the label of the active policy.
func (l *lab) active() string {
	return model.RevisionLabel(l.count(`SELECT active_policy_revision FROM aegis.tenants WHERE id = $1`, l.config.TenantID))
}

// M2.5: a stored revision becomes active again without the console. The same
// checks apply as online, the change is recorded and open reviews end.
func TestStoredRevisionAgain(t *testing.T) {
	c := newReviewed(t, roomy)
	c.grant(c.otto, allowRead, reviewClose)
	stored := c.otto.do("GET", "/api/v1/policies/active", "")
	good := stored.json["revision"].(string)
	c.publishes(c.promised(20))
	now := c.active()
	want(t, c.call(getting("INC-1044")), 403, "no_grant")
	p := c.ask(closeBody)
	c.approve(p)

	state := func() string {
		return fmt.Sprint(c.count(`SELECT generation FROM aegis.tenants`), c.active(), c.count(`SELECT count(*) FROM aegis.policies`), c.count(`SELECT count(*) FROM aegis.events`))
	}
	before := state()
	for _, x := range []struct{ name, revision, replaces, publisher, want string }{
		{"no such revision", "p99", now, "otto", "does not exist"},
		{"not a label", strings.TrimPrefix(good, "p"), now, "otto", "--revision"},
		{"another spelling", "p0" + strings.TrimPrefix(good, "p"), now, "otto", "--revision"},
		{"no revision", "", now, "otto", "--revision"},
		{"not a label to replace", good, "9", "otto", "--replaces"},
		{"nobody", good, now, "", "--publisher"},
		{"stranger", good, now, "mallory", "not an active operator"},
		{"reviewer", good, now, "rita", "not an active operator"},
		{"another active revision", good, good, "otto", now + " is active and not " + good},
	} {
		if out, err := c.again(x.revision, x.replaces, x.publisher); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %q %v", x.name, out, err)
		}
	}
	// This release no longer allows what the revision grants.
	stricter := tickets.Tools()
	for i := range stricter {
		if stricter[i].Name == "incident.get" {
			stricter[i].MinimumDecision = model.RequireApproval
		}
	}
	c.config.connectors = []spec.Connector{ticketsWith(stricter)}
	if out, err := c.again(good, now, "otto"); err == nil || !strings.Contains(err.Error(), "is not valid any more") {
		t.Errorf("a grant below the minimum: %q %v", out, err)
	}
	c.config.connectors = nil
	// Without the revision that it replaces, it only shows what would change.
	out, err := c.again(good, "", "")
	wider := "wider: lab-tickets incident.get: deny to allow for triage-bot, for example with any other incident_id"
	for _, line := range []string{
		now + " is active. With the content of " + good + " (policy/v1) these decisions change:",
		wider,
		"every open review and every unused approval ends as well",
		"nothing was changed, publish with --replaces " + now + " --publisher <operator>",
	} {
		if err != nil || !strings.Contains(out, line) || strings.Contains(out, "incident.close") {
			t.Errorf("without %q: %q %v", line, out, err)
		}
	}
	if after := state(); after != before {
		t.Fatalf("a refused publication changed something: %s, then %s", before, after)
	}

	// It waits for the calls that are being decided.
	release := c.hold(`SELECT pg_advisory_xact_lock_shared(hashtextextended('aegis.configuration:` + c.config.TenantID.String() + `', 0))`)
	done := make(chan struct{})
	go func() { defer close(done); out, err = c.again(good, now, "otto") }()
	c.waiting(1)
	if after := state(); after != before {
		t.Errorf("published beside a call: %s, then %s", before, after)
	}
	generation := c.count(`SELECT generation FROM aegis.tenants`)
	release()
	<-done
	// It says again what became wider, for whoever did not look before.
	if err != nil || !strings.HasPrefix(out, c.active()+" is active with the content of "+good+" (policy/v1) and replaces "+now+". These decisions changed:\n"+wider) ||
		!strings.HasSuffix(out, "\nevery open review and every unused approval ended as well") {
		t.Fatalf("%q %v", out, err)
	}
	if n := c.count(`SELECT generation FROM aegis.tenants`); n != generation+1 {
		t.Errorf("generation %d, then %d", generation, n)
	}
	// The running gateway follows at once.
	want(t, c.call(getting("INC-1044")), 200, "completed")
	want(t, c.resume(p, closeBody), 409, "approval_invalidated")
	active := c.otto.do("GET", "/api/v1/policies/active", "")
	if active.json["digest"] != stored.json["digest"] || active.json["revision"] == good || active.json["publisher"] != "Otto Operator" {
		t.Errorf("active: %s", active.body)
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE kind = 'policy.published' AND payload ->> 'actor_type' = 'offline_operator'
		AND payload -> 'safe_summary' ->> 'publisher_id' = $1 AND 'p' || (payload -> 'safe_summary' ->> 'copy_of_revision') = $2`, c.personID("otto"), good); n != 1 {
		t.Errorf("%d events", n)
	}
	// The same command once more changes nothing.
	before = state()
	for _, replaces := range []string{now, c.active(), ""} {
		if out, err := c.again(good, replaces, "otto"); err != nil || !strings.Contains(out, "nothing was changed") || state() != before {
			t.Errorf("%q %v: %s, then %s", out, err, before, state())
		}
	}
	// Whoever answers for the policy cannot approve under it.
	q := c.ask(closeBody)
	c.apply(`{"people":[{"slug":"otto","display_name":"Otto Operator","issuer":"` + c.config.OIDC.Issuer + `","subject":"lab-operator","status":"active","roles":["reviewer"]}],"integrations":[]}`)
	want(t, c.as("lab-operator").vote(q.approval, "1", "approve", "matches_ticket"), 403, "publisher_cannot_review")
	if out, err := c.again(now, c.active(), "otto"); err == nil || !strings.Contains(err.Error(), "not an active operator") {
		t.Errorf("a former operator published: %q %v", out, err)
	}
	c.apply(`{"people":[{"slug":"otto","display_name":"Otto Operator","issuer":"","subject":"","status":"disabled","roles":["operator"]}],"integrations":[]}`)
	if out, err := c.again(now, c.active(), "otto"); err == nil || !strings.Contains(err.Error(), "not an active operator") {
		t.Errorf("a person who left published: %q %v", out, err)
	}
	c.checkLedger()
}

// M2.5: somebody publishes between the look at the difference and the
// publication, or both at the same time. The newer policy stays.
func TestStoredRevisionIsNotForced(t *testing.T) {
	c := newReviewed(t, roomy)
	good := c.active()
	c.publishes(c.promised(20))
	seen := c.active()
	c.publishes(c.promised(5))
	newer := c.active()
	if out, err := c.again(good, seen, "otto"); err == nil || !strings.Contains(err.Error(), newer+" is active and not "+seen) || !strings.Contains(err.Error(), "without --replaces") || c.active() != newer {
		t.Errorf("%q %v, active %s", out, err, c.active())
	}
	// Two of them at the same time: only one publishes.
	out, errs := make([]string, 2), make([]error, 2)
	release := c.hold(`SELECT pg_advisory_xact_lock_shared(hashtextextended('aegis.configuration:` + c.config.TenantID.String() + `', 0))`)
	var both sync.WaitGroup
	for i, revision := range []string{good, seen} {
		both.Go(func() { out[i], errs[i] = c.again(revision, newer, "otto") })
	}
	c.waiting(2)
	release()
	both.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Errorf("%q %v", out, errs)
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE payload -> 'safe_summary' ->> 'copy_of_revision' IS NOT NULL`); n != 1 {
		t.Errorf("%d publications", n)
	}
	// Of two equal commands one publishes. The other one does not claim it, also
	// not in the name of a person who does not exist.
	c.publishes(c.promised(7))
	now := c.active()
	release = c.hold(`SELECT pg_advisory_xact_lock_shared(hashtextextended('aegis.configuration:` + c.config.TenantID.String() + `', 0))`)
	both.Go(func() { out[0], errs[0] = c.again(good, now, "otto") })
	c.waiting(1)
	both.Go(func() { out[1], errs[1] = c.again(good, now, "mallory") })
	c.waiting(2)
	release()
	both.Wait()
	if errs[0] != nil || !strings.Contains(out[0], " and replaces "+now) {
		t.Errorf("the first one: %q %v", out[0], errs[0])
	}
	if errs[1] != nil || out[1] != c.active()+" is active and has the same content, nothing was changed" {
		t.Errorf("the second one: %q %v", out[1], errs[1])
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE payload -> 'safe_summary' ->> 'copy_of_revision' IS NOT NULL`); n != 2 {
		t.Errorf("%d publications", n)
	}
	// A difference that it cannot find counts as wider.
	many := []string{c.rule("reads", "exact", "incident.get", "allow")}
	for i := range 70 {
		many = append(many, c.rule(fmt.Sprintf("close-%d", i), "conditional@1", "incident.close", "require_approval", fmt.Sprintf(`{"resource":{"equals":"INC-%d"},"arguments":{"expected_version":{"equals":%d}}}`, i+1, 10*i+10)))
	}
	c.publishes(c.triage("triage-bot", many...))
	if out, err := c.again(good, "", ""); err != nil || !strings.Contains(out, "possibly wider, too many conditions to compare: lab-tickets incident.close: require_approval to require_approval for triage-bot") {
		t.Errorf("%q %v", out, err)
	}
	c.checkLedger()
}

// M2.5: the active policy is a damaged copy of the revision that shall come
// back. The digests are equal, but only one of the two can be used.
func TestWayBackFromDamagedPolicy(t *testing.T) {
	c := newReviewed(t, roomy)
	c.grant(c.otto, allowRead)
	good := c.active()
	c.publishes(c.promised(20))
	if out, err := c.again(good, c.active(), "otto"); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	damaged := c.active()
	c.rewrite(`UPDATE aegis.policies SET content = content || ' ' WHERE revision = (SELECT max(revision) FROM aegis.policies) AND $1`, true)
	want(t, c.call(getBody), 503, "policy_unavailable")
	if out, err := c.again(good, "", ""); err != nil || !strings.Contains(out, "this release cannot evaluate "+damaged) {
		t.Errorf("%q %v", out, err)
	}
	if out, err := c.again(good, damaged, "otto"); err != nil || !strings.Contains(out, "this release cannot evaluate "+damaged) || c.active() == damaged {
		t.Errorf("%q %v", out, err)
	}
	want(t, c.call(getBody), 200, "completed")
	c.checkLedger()
}

// M2.5: the connection ends at a COMMIT. Only a publication can be in doubt, not
// a look at the difference.
func TestStoredRevisionLostCommit(t *testing.T) {
	c, cut := withCutter(t, roomy)
	good := c.active()
	c.publishes(c.promised(20))
	seen := c.active()
	done := cut.cut(lost)
	if out, err := c.again(good, "", ""); err == nil || !errors.Is(err, ports.ErrUnavailable) || errors.Is(err, ports.ErrCommitUncertain) {
		t.Errorf("a look: %q %v", out, err)
	}
	finished(t, done)

	var out string
	var err error
	release := c.hold(`SELECT pg_advisory_xact_lock_shared(hashtextextended('aegis.configuration:` + c.config.TenantID.String() + `', 0))`)
	ended := make(chan struct{})
	go func() { defer close(ended); out, err = c.again(good, seen, "otto") }()
	c.waiting(1)
	done = cut.cut(lost)
	release()
	finished(t, done)
	<-ended
	if err == nil || !strings.Contains(err.Error(), "run the command again") {
		t.Errorf("a publication: %q %v", out, err)
	}
	if out, err := c.again(good, seen, "otto"); err != nil || !strings.Contains(out, "nothing was changed") {
		t.Errorf("once more: %q %v", out, err)
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE payload -> 'safe_summary' ->> 'copy_of_revision' IS NOT NULL`); n != 1 {
		t.Errorf("%d publications", n)
	}
	c.checkLedger()
}

// M2.5: a policy from a later release that this one cannot evaluate. The command
// still leads back.
func TestWayBackFromUnknownPolicy(t *testing.T) {
	c := newReviewed(t, roomy)
	c.grant(c.otto, allowRead)
	good := c.otto.do("GET", "/api/v1/policies/active", "").json["revision"].(string)
	c.publishes(c.promised(20))
	c.rewrite(`UPDATE aegis.policies SET content = replace(content, 'policy/v2', 'policy/v9'), schema = 'policy/v9', digest = encode(sha256(replace(content, 'policy/v2', 'policy/v9')::bytea), 'hex')
		WHERE revision = (SELECT max(revision) FROM aegis.policies) AND $1`, true)
	sent := c.tickets.Stats().Requests
	want(t, c.call(getBody), 503, "policy_unavailable")
	if out, err := c.again(good, "", ""); err != nil || !strings.Contains(out, "cannot say what becomes wider") {
		t.Fatalf("%q %v", out, err)
	}
	if out, err := c.again(good, c.active(), "otto"); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	want(t, c.call(getBody), 200, "completed")
	if n := c.tickets.Stats().Requests - sent; n != 1 {
		t.Errorf("%d calls were sent", n)
	}
	c.checkLedger()
}
