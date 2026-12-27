package main

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/manage"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy"
	"github.com/Bol-F/Aegis/internal/policy/rules"
)

// The mock of the console should find the same problems in a policy as the server,
// and the same differences between two. Both run these documents. What none of them
// covers can still differ.
type sharedPolicies struct {
	agent, integration uuid.UUID
	refs               policy.References
}

func shared(t *testing.T, name string, into any) sharedPolicies {
	t.Helper()
	data, err := os.ReadFile("../../tests/fixtures/policies/" + name)
	if err != nil {
		t.Fatal(err)
	}
	agent, other, integration := uuid.New(), uuid.New(), uuid.New()
	text := strings.NewReplacer("$agent", agent.String(), "$other", other.String(), "$stranger", uuid.New().String()).Replace(string(data))
	if err := json.Unmarshal([]byte(text), into); err != nil {
		t.Fatal(err)
	}
	// The mock of the console knows the tools of the ticket service only.
	catalog, err := connectors.NewCatalog([]spec.Connector{tickets.Connector})
	if err != nil {
		t.Fatal(err)
	}
	tools, err := manage.PolicyTools(catalog)
	if err != nil {
		t.Fatal(err)
	}
	return sharedPolicies{agent, integration, policy.References{Agents: map[uuid.UUID]bool{agent: true, other: true}, Integrations: map[uuid.UUID]bool{integration: true}, Tools: tools}}
}

// document changes one valid document with one plain rule. nil takes a member away.
func (s sharedPolicies) document(t *testing.T, with map[string]any, list []map[string]any) policy.Document {
	t.Helper()
	change := func(from, with map[string]any) map[string]any {
		maps.Copy(from, with)
		maps.DeleteFunc(from, func(_ string, v any) bool { return v == nil })
		return from
	}
	rules := []any{}
	for i, r := range list {
		rules = append(rules, change(map[string]any{"id": fmt.Sprintf("rule-%d", i), "kind": "exact", "agent_id": s.agent.String(), "integration_id": s.integration.String(),
			"tool": "incident.close", "effect": "deny", "reason": "synthetic_reason"}, r))
	}
	text, err := json.Marshal(change(map[string]any{"schema": "policy/v2", "id": "synthetic-policy", "rules": rules}, with))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := policy.Parse(text)
	if err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return doc
}

func TestSharedPolicyProblems(t *testing.T) {
	var file struct {
		Cases []struct {
			Name     string           `json:"name"`
			Document map[string]any   `json:"document"`
			Rules    []map[string]any `json:"rules"`
			Repeat   int              `json:"repeat"`
			Problems []policy.Problem `json:"problems"`
		} `json:"cases"`
		Reserved []model.Reason `json:"reserved"`
	}
	s := shared(t, "problems.json", &file)
	if len(file.Cases) < 60 {
		t.Errorf("only %d documents", len(file.Cases))
	}
	if want := slices.Sorted(maps.Keys(model.ReservedReasons())); !slices.Equal(file.Reserved, want) {
		t.Errorf("the reserved reasons are %q, want %q", file.Reserved, want)
	}
	for _, x := range file.Cases {
		if x.Rules == nil {
			x.Rules = slices.Repeat([]map[string]any{{}}, max(1, x.Repeat))
		}
		if got := policy.Check(s.document(t, x.Document, x.Rules), rules.BuiltIn(), s.refs); !slices.Equal(got, x.Problems) {
			t.Errorf("%s: %v, want %v", x.Name, got, x.Problems)
		}
	}
}

func TestSharedPolicyChanges(t *testing.T) {
	type example struct {
		Arguments map[string]any       `json:"arguments"`
		Alike     map[string]int       `json:"alike"`
		Other     []string             `json:"other"`
		Absent    []string             `json:"absent"`
		Calls     map[model.Window]int `json:"calls"`
	}
	type change struct {
		Tool    string         `json:"tool"`
		Before  model.Decision `json:"before"`
		After   model.Decision `json:"after"`
		Widens  bool           `json:"widens"`
		Example *example       `json:"example"`
		More    bool           `json:"more"`
	}
	var file struct {
		Cases []struct {
			Name    string           `json:"name"`
			Before  []map[string]any `json:"before"`
			After   []map[string]any `json:"after"`
			Changes jsontext.Value   `json:"changes"`
			// Access is the most that a request gets with the second policy, and
			// whether that depends on the request.
			Access jsontext.Value `json:"access"`
		} `json:"cases"`
	}
	s := shared(t, "changes.json", &file)
	if len(file.Cases) < 10 {
		t.Errorf("only %d pairs", len(file.Cases))
	}
	compiled := func(list []map[string]any) *policy.Compiled {
		doc := s.document(t, nil, list)
		if bad := policy.Check(doc, rules.BuiltIn(), s.refs); len(bad) > 0 {
			t.Fatal(bad)
		}
		content, digest, err := policy.Encode(doc)
		if err != nil {
			t.Fatal(err)
		}
		out, err := policy.Compile(content, digest, rules.BuiltIn())
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, x := range file.Cases {
		got, access := []change{}, map[string][2]any{}
		for tool, described := range s.refs.Tools {
			o := compiled(x.After).Outlook(s.agent, s.integration, tool, described.Minimum)
			access[tool] = [2]any{o.Decision, o.Varies}
		}
		for _, c := range policy.Compare(compiled(x.Before), compiled(x.After), []uuid.UUID{s.agent}, []uuid.UUID{s.integration}, s.refs.Tools) {
			next := change{c.Tool, c.Before.Decision, c.After.Decision, c.Widens(), nil, c.More}
			if e := c.Example; e != nil {
				next.Example = &example{e.Arguments, e.Alike, e.Other, e.Absent, e.Calls}
			}
			got = append(got, next)
		}
		for _, both := range []struct {
			got  any
			want jsontext.Value
		}{{got, x.Changes}, {access, x.Access}} {
			text, err := json.Marshal(both.got, json.Deterministic(true))
			if err != nil {
				t.Fatal(err)
			}
			want := slices.Clone(both.want)
			if err := errors.Join(want.Canonicalize(), (*jsontext.Value)(&text).Canonicalize()); err != nil {
				t.Fatal(err)
			}
			if string(text) != string(want) {
				t.Errorf("%s: %s, want %s", x.Name, text, want)
			}
		}
	}
}
