package main

import (
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

func (c *reviewed) shown(call string) (status, resource string) {
	c.t.Helper()
	r := c.otto.do("GET", "/api/v1/calls/"+call, "")
	if r.status != 200 {
		c.t.Fatalf("call: %d %s", r.status, r.body)
	}
	return r.json["verification"].(map[string]any)["status"].(string), r.json["resource"].(string)
}

// M1: the resource of a tool may have any name. Changing it is still found, and
// a release that does not know the tool claims nothing.
func TestOtherResourceField(t *testing.T) {
	c := newReviewed(t)
	families := append(connectors.BuiltIn(), connectors.Family{Kind: "changes@1", Tools: []ports.Tool{changeTool(1)}})
	c.release(families...)
	r := c.call(changeBody)
	want(t, r, 403, "no_grant")
	id := r.json["call_id"].(string)
	if status, resource := c.shown(id); status != "none" || resource != "CHG-7" {
		t.Errorf("a plain denial is %s for %s", status, resource)
	}
	if r := c.otto.do("GET", "/api/v1/events?call_id="+id, ""); r.status != 200 || !strings.Contains(r.body, `"resource":"CHG-7"`) {
		t.Errorf("events: %d %s", r.status, r.body)
	}
	set := func(resource string) { c.rewrite(`UPDATE aegis.calls SET resource = $2 WHERE id = $1`, id, resource) }
	for _, changed := range []string{"CHG-8", ""} {
		set(changed)
		if status, _ := c.shown(id); status != "mismatch" {
			t.Errorf("the resource %q is %s", changed, status)
		}
	}
	set("CHG-7")

	// One release back.
	c.release()
	if status, _ := c.shown(id); status != "unavailable" {
		t.Errorf("an unknown tool is %s", status)
	}
	for _, changed := range []string{"CHG-8", ""} {
		set(changed)
		if status, _ := c.shown(id); status != "mismatch" {
			t.Errorf("unknown tool: the resource %q is %s", changed, status)
		}
	}
}

// A reviewer sees the resource that the descriptor names.
func TestReviewedResource(t *testing.T) {
	c := newReviewed(t)
	write := changeTool(2)
	write.Name, write.Effect, write.MinimumDecision = "change.apply", model.Write, model.RequireApproval
	c.release(connectors.Family{Kind: connectors.DisabledKind}, connectors.Family{Kind: tickets.Kind, Tools: append(tickets.Tools(), write)})
	c.apply(`{"people":[],"integrations":` + ticketsIntegration + `}`)
	if r := c.grant(c.otto, "triage-bot change.apply require_approval"); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	p := c.ask(strings.Replace(changeBody, "change.get", "change.apply", 1))
	if r := c.rita.do("GET", "/api/v1/approvals/"+p.approval, ""); r.json["resource"] != "CHG-7" {
		t.Errorf("review: %s", r.body)
	}
	c.release()
	if r := c.rita.do("GET", "/api/v1/approvals/"+p.approval, ""); r.status != 200 || r.json["resource"] != nil {
		t.Errorf("review of an unknown tool: %d %s", r.status, r.body)
	}
}

// A request that names nothing is refused before a decision.
func TestEmptyResource(t *testing.T) {
	c := newReviewed(t)
	c.release(append(connectors.BuiltIn(), connectors.Family{Kind: "changes@1", Tools: []ports.Tool{changeTool(1)}})...)
	calls := c.calls()
	want(t, c.call(strings.Replace(changeBody, "CHG-7", "", 1)), 400, "invalid_request")
	if c.calls() != calls {
		t.Error("the request has a call record")
	}
}
