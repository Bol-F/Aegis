package policy

import (
	"errors"
	"slices"
	"testing"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy/rules"
)

var (
	agent       = uuid.MustParse("11111111-1111-4111-8111-111111111111")
	other       = uuid.MustParse("22222222-2222-4222-8222-222222222222")
	integration = uuid.MustParse("33333333-3333-4333-8333-333333333333")
)

func rule(id string, effect model.Decision, tool string) rules.Rule {
	return rules.Rule{ID: id, Kind: "exact", AgentID: agent, IntegrationID: integration, Tool: tool, Effect: string(effect), Reason: "test_" + "reason"}
}

func compile(t *testing.T, rs ...rules.Rule) *Compiled {
	t.Helper()
	content, digest, err := Encode(Document{Schema: Schema, ID: "lab-policy", Rules: rs})
	if err != nil {
		t.Fatal(err)
	}
	c, err := Compile(content, digest, rules.BuiltIn())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEvaluatePrecedence(t *testing.T) {
	in := rules.Input{AgentID: agent, IntegrationID: integration, Tool: "incident.get"}
	cases := []struct {
		name  string
		rules []rules.Rule
		floor model.Decision
		want  model.Decision
		rule  string
		why   model.Reason
	}{
		{"no rule denies", nil, model.Allow, model.Deny, "", model.ReasonNoGrant},
		{"allow", []rules.Rule{rule("a-allow", model.Allow, "incident.get")}, model.Allow, model.Allow, "a-allow", "test_reason"},
		{"review beats allow", []rules.Rule{rule("a-allow", model.Allow, "incident.get"), rule("z-review", model.RequireApproval, "incident.get")}, model.Allow, model.RequireApproval, "z-review", "test_reason"},
		{"deny beats all", []rules.Rule{rule("a-allow", model.Allow, "incident.get"), rule("b-review", model.RequireApproval, "incident.get"), rule("z-deny", model.Deny, "incident.get")}, model.Allow, model.Deny, "z-deny", "test_reason"},
		{"first ID is shown", []rules.Rule{rule("z-deny", model.Deny, "incident.get"), rule("b-deny", model.Deny, "incident.get")}, model.Allow, model.Deny, "b-deny", "test_reason"},
		{"another tool does not match", []rules.Rule{rule("a-allow", model.Allow, "incident.close")}, model.Allow, model.Deny, "", model.ReasonNoGrant},
		{"floor stops a direct grant", []rules.Rule{rule("a-allow", model.Allow, "incident.get")}, model.RequireApproval, model.Deny, "a-allow", model.ReasonBelowMinimum},
		{"floor accepts review", []rules.Rule{rule("a-review", model.RequireApproval, "incident.get")}, model.RequireApproval, model.RequireApproval, "a-review", "test_reason"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := compile(t, c.rules...).Evaluate(in, c.floor)
			if got.Decision != c.want || got.Rule != c.rule || got.Reason != c.why {
				t.Fatalf("got %+v", got)
			}
			if len(got.Matched) > 0 && (got.Matched[0] != c.rule || !slices.IsSorted(got.Matched[1:])) {
				t.Fatalf("the deciding rule is not first: %v", got.Matched)
			}
		})
	}
	stranger := in
	stranger.AgentID = other
	if got := compile(t, rule("a-allow", model.Allow, "incident.get")).Evaluate(stranger, model.Allow); got.Decision != model.Deny {
		t.Fatalf("another agent matched: %+v", got)
	}
}

func TestCheckReportsEveryProblem(t *testing.T) {
	refs := References{
		Agents:       map[uuid.UUID]bool{agent: true},
		Integrations: map[uuid.UUID]bool{integration: true},
		Floors:       map[string]model.Decision{"incident.get": model.Allow, "incident.close": model.RequireApproval},
	}
	bad := func(change func(*rules.Rule)) Document {
		r := rule("rule-one", model.Deny, "incident.get")
		change(&r)
		return Document{Schema: Schema, ID: "lab-policy", Rules: []rules.Rule{r}}
	}
	cases := []struct {
		name string
		doc  Document
		want Problem
	}{
		{"direct close", bad(func(r *rules.Rule) { r.Tool = "incident.close"; r.Effect = "allow" }), Problem{"rules[0].effect", BelowMinimumDecision}},
		{"unknown agent", bad(func(r *rules.Rule) { r.AgentID = other }), Problem{"rules[0].agent_id", UnknownAgent}},
		{"unknown integration", bad(func(r *rules.Rule) { r.IntegrationID = other }), Problem{"rules[0].integration_id", UnknownIntegration}},
		{"unknown tool", bad(func(r *rules.Rule) { r.Tool = "shell.run" }), Problem{"rules[0].tool", UnknownTool}},
		{"unknown kind", bad(func(r *rules.Rule) { r.Kind = "script" }), Problem{"rules[0].kind", UnknownKind}},
		{"unknown effect", bad(func(r *rules.Rule) { r.Effect = "log_only" }), Problem{"rules[0].effect", InvalidValue}},
		{"reserved reason", bad(func(r *rules.Rule) { r.Reason = "no_grant" }), Problem{"rules[0].reason", ReservedReason}},
		{"params on exact", bad(func(r *rules.Rule) { r.Params = []byte(`{}`) }), Problem{"rules[0].params", InvalidValue}},
		{"schema", Document{Schema: "policy/v2", ID: "lab-policy", Rules: []rules.Rule{}}, Problem{"schema", InvalidValue}},
		{"no list", Document{Schema: Schema, ID: "lab-policy"}, Problem{"rules", InvalidValue}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Check(c.doc, rules.BuiltIn(), refs); len(got) != 1 || got[0] != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
	duplicate := Document{Schema: Schema, ID: "lab-policy", Rules: []rules.Rule{rule("same-id", model.Deny, "incident.get"), rule("same-id", model.Allow, "incident.get")}}
	if got := Check(duplicate, rules.BuiltIn(), refs); len(got) != 1 || got[0].Code != DuplicateRuleID {
		t.Fatalf("duplicate: %+v", got)
	}
}

func TestCompileRefusesWhatItCannotEvaluate(t *testing.T) {
	content, digest, err := Encode(Document{Schema: Schema, ID: "lab-policy", Rules: []rules.Rule{rule("a-allow", model.Allow, "incident.get")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compile(append(content, ' '), digest, rules.BuiltIn()); !errors.Is(err, ErrUnusable) {
		t.Fatalf("changed content accepted: %v", err)
	}
	future := []byte(`{"id":"lab-policy","rules":[{"agent_id":"11111111-1111-4111-8111-111111111111","effect":"allow","id":"x1","integration_id":"33333333-3333-4333-8333-333333333333","kind":"future","reason":"ok_then","tool":"incident.get"}],"schema":"policy/v1"}`)
	if _, err := Compile(future, Digest(future), rules.BuiltIn()); !errors.Is(err, ErrUnusable) {
		t.Fatalf("unknown kind accepted: %v", err)
	}
}

func TestRegistryRejectsDuplicates(t *testing.T) {
	kind, _ := rules.BuiltIn().Lookup("exact")
	if _, err := rules.NewRegistry(kind, kind); err == nil {
		t.Fatal("duplicate kind accepted")
	}
}
