package main

import (
	"fmt"
	"net/http/httptest"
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
		OutputSchema: []byte(`{"type":"object"}`),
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
	return spec.Connector{Kind: "changes@1", Tools: []ports.Tool{changeTool(1)}, Build: func([]byte) (spec.Exchange, error) { return nil, nil }}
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

// toolSet returns what an operator sees: the state on the integrations page
// and the integrations that the health page names.
func (c *reviewed) toolSet() (set string, tools map[string]bool, health string) {
	c.t.Helper()
	r := c.otto.do("GET", "/api/v1/integrations", "")
	item := r.json["items"].([]any)[0].(map[string]any)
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
	changed[0].OutputSchema = []byte(`{"type":"object"}`)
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
	if set, tools, health := c.toolSet(); set != "none" || tools["incident.get"] || health != "[]" {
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
	changed[0].OutputSchema = []byte(`{"type":"object"}`)
	p.release(ticketsWith(changed))
	if got := list(); strings.Contains(got, "incident.get") || !strings.Contains(got, `"tools":[]`) {
		t.Errorf("after: %s", got)
	}
}
