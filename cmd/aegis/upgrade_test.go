package main

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

// change is the request of a synthetic tool whose resource is not an incident.
type change struct{ ID string }

func (c change) Fields() map[string]any  { return map[string]any{"change_id": c.ID} }
func (c change) Summary() map[string]any { return c.Fields() }

func changeTool(since int) ports.Tool {
	return ports.Tool{Name: "change.get", Title: "Read change", Description: "Synthetic.", Effect: model.Read, MinimumDecision: model.Allow, Since: since, ResourceField: "change_id",
		InputSchema:  []byte(`{"type":"object","additionalProperties":false,"required":["change_id"],"properties":{"change_id":{"type":"string"}}}`),
		OutputSchema: []byte(`{"type":"object","properties":{"status":{"type":"string"}}}`),
		Decode: func(raw []byte) (model.Arguments, error) {
			var in struct {
				ID *string `json:"change_id"`
			}
			if err := strict.Decode(raw, &in); err != nil {
				return nil, err
			}
			if in.ID == nil {
				return nil, strict.Fail(strict.InvalidValue)
			}
			return change{*in.ID}, nil
		}}
}

const changeBody = `{"integration_id":"lab-tickets","tool":"change.get","arguments":{"change_id":"CHG-7"}}`

const allowChange = "triage-bot change.get allow"

// ticketsWith is a release whose ticket connector has other tools.
func ticketsWith(tools []ports.Tool) spec.Connector {
	c := tickets.Connector
	c.Tools = tools
	return c
}

// changes is another connector that a later release adds.
func changes() spec.Connector {
	return spec.Connector{Kind: "changes@1", Tools: []ports.Tool{changeTool(1)}, Build: tickets.Connector.Build}
}

// release starts the process again with other connectors, as a new version does.
func (l *lab) release(list ...spec.Connector) {
	l.t.Helper()
	l.config.connectors = list
	l.start()
}

func (l *lab) readyz() int {
	rec := httptest.NewRecorder()
	l.app.management.ServeHTTP(rec, httptest.NewRequest("GET", "http://"+managementHost+"/readyz", nil))
	return rec.Code
}

// integration is what the integrations page says about one of them.
func (b *browser) integration(slug string) map[string]any {
	b.l.t.Helper()
	r := b.do("GET", "/api/v1/integrations", "")
	for _, each := range r.json["items"].([]any) {
		if item := each.(map[string]any); item["id"] == slug {
			return item
		}
	}
	b.l.t.Fatalf("%s is not listed: %s", slug, r.body)
	return nil
}

// toolSet returns what an operator sees: the state on the integrations page
// and the integrations that the health page names.
func (c *reviewed) toolSet() (set string, tools map[string]bool, health string) {
	c.t.Helper()
	item := c.otto.integration("lab-tickets")
	tools = map[string]bool{}
	for _, each := range item["tools"].([]any) {
		tool := each.(map[string]any)
		tools[tool["name"].(string)] = tool["dispatch_enabled"].(bool)
	}
	return item["tool_set"].(string), tools, fmt.Sprint(c.otto.do("GET", "/api/v1/health", "").json["outdated_integrations"])
}

// M1: a tool of another connector changes nothing for an integration, not even
// for a write that was approved before the upgrade.
func TestNewConnector(t *testing.T) {
	c := newReviewed(t)
	want(t, c.call(getBody), 200, "completed")
	p := c.ask(closeBody)
	c.approve(p)
	c.release(append(connectors.BuiltIn(), changes())...)
	want(t, c.call(getBody), 200, "completed")
	want(t, c.resume(p, closeBody), 200, "completed")
	set, tools, health := c.toolSet()
	if set != "current" || len(tools) != 2 || !tools["incident.get"] || !tools["incident.close"] || health != "[]" {
		t.Errorf("tool set %s, tools %v, health %s", set, tools, health)
	}
	// The other connector's tool cannot be used here, even if a rule allows it.
	if r := c.grant(c.otto, allowRead, allowChange); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	want(t, c.call(changeBody), 503, "dispatch_disabled")
}

// M1: a new tool of the same connector waits for the operator, and the tools
// that were applied go on.
func TestNewTool(t *testing.T) {
	c := newReviewed(t)
	p := c.ask(closeBody)
	c.approve(p)
	c.release(ticketsWith(append(tickets.Tools(), changeTool(2))))
	want(t, c.call(getBody), 200, "completed")
	want(t, c.resume(p, closeBody), 200, "completed")
	if r := c.grant(c.otto, allowRead, allowChange); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	calls := c.calls()
	want(t, c.call(changeBody), 503, "dispatch_disabled")
	if c.calls() != calls {
		t.Error("a tool that nobody applied has a call record")
	}
	set, tools, health := c.toolSet()
	if set != "older" || !tools["incident.get"] || tools["change.get"] || !strings.Contains(health, "lab-tickets") || !strings.Contains(health, "older") {
		t.Errorf("tool set %s, tools %v, health %s", set, tools, health)
	}
	if !strings.Contains(c.logs.String(), `"tool_set":"older"`) {
		t.Error("the start does not warn")
	}
	if done := c.apply(`{"people":[],"integrations":` + ticketsIntegration + `}`); len(done) != 1 {
		t.Errorf("apply: %v", done)
	}
	if set, tools, health = c.toolSet(); set != "current" || !tools["change.get"] || health != "[]" {
		t.Errorf("after apply: tool set %s, tools %v, health %s", set, tools, health)
	}
	// The call is now admitted. The ticket client has no such operation.
	if c.call(changeBody); c.calls() != calls+1 {
		t.Error("the applied tool is still refused")
	}
	want(t, c.call(getBody), 200, "completed")
}

// M1: a changed tool closes its own integration, and an operator can see why.
func TestChangedTool(t *testing.T) {
	c := newReviewed(t)
	changed := tickets.Tools()
	changed[0].OutputSchema = []byte(`{"type":"object","properties":{"incident_id":{"type":"string"},"version":{"type":"integer"},"status":{"type":"string"}}}`)
	c.release(ticketsWith(changed))
	want(t, c.call(getBody), 503, "dispatch_disabled")
	set, tools, health := c.toolSet()
	if set != "unknown" || tools["incident.get"] || tools["incident.close"] || !strings.Contains(health, "unknown") || c.readyz() != 200 {
		t.Errorf("tool set %s, tools %v, health %s, readyz %d", set, tools, health, c.readyz())
	}
	if !strings.Contains(c.logs.String(), `"tool_set":"unknown"`) {
		t.Error("the start does not warn")
	}
	c.apply(`{"people":[],"integrations":` + ticketsIntegration + `}`)
	want(t, c.call(getBody), 200, "completed")
}

// Earlier releases stored the digest of the ticket tools with every connector.
// Without tools the digest means nothing, so it causes no new revision.
func TestDisabledIntegration(t *testing.T) {
	c := newReviewed(t)
	off := `{"people":[],"integrations":[{"slug":"lab-tickets","connector":"disabled@1","target_ref":"lab","target_label":"Lab ticket service"}]}`
	c.apply(off)
	c.rewrite(`UPDATE aegis.integration_revisions SET catalog_digest = $1 WHERE connector = 'disabled@1'`, strings.Repeat("0a", 32))
	if done := c.apply(off); len(done) != 0 {
		t.Errorf("apply: %v", done)
	}
	if set, tools, health := c.toolSet(); set != "none" || fmt.Sprint(tools) != "map[incident.close:false incident.get:false issue.get:false]" || health != "[]" {
		t.Errorf("tool set %s, tools %v, health %s", set, tools, health)
	}
	want(t, c.call(getBody), 503, "dispatch_disabled")
}

// M1: discovery does not offer a tool that a call would refuse.
func TestDiscoveryAfterChange(t *testing.T) {
	p := newProtocol(t)
	list := func() string { return p.post(p.token(), "tools/list", rpc("tools/list", "")).body }
	if got := list(); !strings.Contains(got, "incident.get") {
		t.Fatalf("before: %s", got)
	}
	changed := tickets.Tools()
	changed[0].OutputSchema = []byte(`{"type":"object","properties":{"status":{"type":"string"}}}`)
	p.release(ticketsWith(changed))
	if got := list(); strings.Contains(got, "incident.get") || !strings.Contains(got, `"tools":[]`) {
		t.Errorf("after: %s", got)
	}
}

// M2: the endpoint serves exactly one integration. The start says so when that
// one has nothing to offer, and the integrations page lists no tool of another
// connector.
func TestMCPServesOneIntegration(t *testing.T) {
	const nothing = "the MCP endpoint serves exactly one integration, and this one offers it no tool"
	p := newProtocol(t)
	started := func(integration string) string {
		t.Helper()
		p.logs = &bytes.Buffer{} // the process before may still write to the old one
		p.config.MCP.Integration = integration
		p.start()
		return p.logs.String()
	}
	if got := started("lab-tickets"); strings.Contains(got, nothing) {
		t.Errorf("a usable integration: %s", got)
	}
	if got := started("lab-ticket"); !strings.Contains(got, nothing) || !strings.Contains(got, `"integration":"lab-ticket"`) {
		t.Errorf("an integration that does not exist: %s", got)
	}

	p.config.connectors = append(connectors.BuiltIn(), changes())
	if got := started("lab-tickets"); strings.Contains(got, nothing) {
		t.Errorf("another connector: %s", got)
	}
	if got := p.offered(); got != "[incident.get]" {
		t.Errorf("the page lists %s", got)
	}

	onlyWrites := tickets.Tools()
	onlyWrites = slices.DeleteFunc(onlyWrites, func(d ports.Tool) bool { return d.Effect == model.Read })
	p.config.connectors = []spec.Connector{ticketsWith(onlyWrites), changes()}
	if got := started("lab-tickets"); !strings.Contains(got, nothing) {
		t.Errorf("an integration without reads: %s", got)
	}
	if got := p.offered(); got != "[]" {
		t.Errorf("the page lists %s", got)
	}

	reviewed := tickets.Tools()
	for i := range reviewed {
		reviewed[i].MinimumDecision = model.RequireApproval
	}
	changed := tickets.Tools()
	changed[0].Title, changed[0].OutputSchema = "Changed", []byte(`{"type":"object","properties":{"status":{"type":"string"}}}`)
	for _, x := range []struct {
		name, integration string
		connector         spec.Connector
	}{
		{"every read needs a review", ticketsIntegration, ticketsWith(reviewed)},
		{"changed tool", "", ticketsWith(changed)}, // still applied with the tools of the case before
		{"no credential for reads", strings.Replace(ticketsIntegration, `"read_credential":"reader",`, "", 1), tickets.Connector},
		{"disabled", strings.Replace(ticketsIntegration, "tickets@1", "disabled@1", 1), tickets.Connector},
	} {
		p.config.connectors = []spec.Connector{x.connector, changes()}
		if x.integration != "" {
			p.apply(`{"people":[],"integrations":` + x.integration + `}`)
		}
		if got := started("lab-tickets"); !strings.Contains(got, nothing) {
			t.Errorf("%s: %s", x.name, got)
		}
		// The page says what the endpoint offers.
		if got := p.offered(); got != "[]" {
			t.Errorf("%s: the page lists %s", x.name, got)
		}
		if r := p.post(p.token(), "tools/list", rpc("tools/list", "")); fmt.Sprint(at(r, "result", "tools")) != "[]" {
			t.Errorf("%s: %d %s", x.name, r.status, r.body)
		}
	}
	// The same process offers the read again after the next change.
	p.apply(`{"people":[],"integrations":` + ticketsIntegration + `}`)
	if got := p.offered(); got != "[incident.get]" {
		t.Errorf("enabled again: the page lists %s", got)
	}
}

// offered lists the MCP tools on the integrations page.
func (p *protocol) offered() string {
	p.t.Helper()
	return fmt.Sprint(p.otto.integration("lab-tickets")["mcp"].(map[string]any)["tools"])
}

// M2: an integration that no target serves starts and says why it sends nothing.
func TestIntegrationWithoutTarget(t *testing.T) {
	const missing = "integration has no target that speaks its connector, so nothing is sent"
	c := newReviewed(t)
	c.start()
	if strings.Contains(c.logs.String(), missing) {
		t.Errorf("a usable integration: %s", c.logs.String())
	}
	config := c.config
	c.config.connectors = append(connectors.BuiltIn(), changes())
	for name, change := range map[string]func(TargetConfig) (string, TargetConfig){
		"target of another connector": func(x TargetConfig) (string, TargetConfig) { x.Connector = "changes@1"; return "lab", x },
		"other name":                  func(x TargetConfig) (string, TargetConfig) { return "elsewhere", x },
	} {
		target, changed := change(config.Targets["lab"])
		c.config.Targets = map[string]TargetConfig{target: changed}
		c.logs = &bytes.Buffer{}
		c.start()
		if got := c.logs.String(); !strings.Contains(got, missing) || !strings.Contains(got, `"connector":"tickets@1"`) {
			t.Errorf("%s: %s", name, got)
		}
		want(t, c.call(getBody), 503, "dispatch_disabled")
		if _, tools, _ := c.toolSet(); tools["incident.get"] || tools["incident.close"] {
			t.Errorf("%s: the page offers %v", name, tools)
		}
	}
}
