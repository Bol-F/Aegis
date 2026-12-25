package policy

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"testing"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy/rules"
)

// gen makes small random policies and requests. Few different values make sure
// that rules overlap and that limits are used up.
type gen struct{ *rand.Rand }

const target = "note.write"

func one[T any](g gen, from ...T) T { return from[g.IntN(len(from))] }

func (g gen) condition(kind string) string {
	switch kind {
	case "text":
		if g.IntN(2) == 0 {
			return fmt.Sprintf(`{"equals":"INC-%d"}`, g.IntN(4))
		}
		return fmt.Sprintf(`{"in":["INC-1","INC-%d"]}`, 2+g.IntN(3))
	case "truth":
		return fmt.Sprintf(`{"equals":%v}`, g.IntN(2) == 0)
	}
	least := g.IntN(5)
	return one(g, fmt.Sprintf(`{"at_least":%d}`, least), fmt.Sprintf(`{"at_most":%d}`, least),
		fmt.Sprintf(`{"at_least":%d,"at_most":%d}`, least, least+g.IntN(3)), fmt.Sprintf(`{"in":[%d,%d]}`, least, least+2))
}

func (g gen) rule(id int) rules.Rule {
	r := rules.Rule{ID: fmt.Sprintf("r-%03d", id), Kind: "exact", IntegrationID: integration, Tool: target,
		Effect: string(one(g, model.Deny, model.RequireApproval, model.Allow, model.Allow)), Reason: "test_reason"}
	if g.IntN(3) == 0 {
		r.AgentGroup = "team"
	} else {
		r.AgentID = one(g, agent, other)
	}
	switch g.IntN(4) {
	case 0:
		r.Kind, r.Effect = "limit@1", "deny"
		r.Params = jsontext.Value(fmt.Sprintf(`{"calls":%d,"per":%q}`, 1+g.IntN(3), one(g, "minute", "hour")))
	case 1, 2:
		r.Kind = "conditional@1"
		resource := ""
		if g.IntN(2) == 0 {
			resource = `"resource":` + g.condition("text") + ","
		}
		r.Params = jsontext.Value("{" + resource + `"arguments":{` + one(g, `"version":`+g.condition("number"), `"urgent":`+g.condition("truth"),
			`"version":`+g.condition("number")+`,"text":`+g.condition("text")) + "}}")
	}
	return r
}

func (g gen) document() Document {
	d := v2(map[string][]uuid.UUID{"team": {agent, third}})
	for i := range g.IntN(6) {
		d.Rules = append(d.Rules, g.rule(i))
	}
	return d
}

func (g gen) plus(d Document, r rules.Rule) Document {
	d.Rules = append(slices.Clone(d.Rules), r)
	return d
}

func (g gen) input() rules.Input {
	in := rules.Input{AgentID: one(g, agent, other, third), IntegrationID: integration, Tool: target, Resource: fmt.Sprintf("INC-%d", g.IntN(6)),
		Used: map[model.Window]int{model.WindowMinute: g.IntN(5), model.WindowHour: g.IntN(5)}}
	in.Arguments = map[string]any{"incident_id": in.Resource}
	if g.IntN(3) > 0 {
		in.Arguments["version"] = int64(g.IntN(9) - 1)
	}
	if g.IntN(3) > 0 {
		in.Arguments["urgent"] = g.IntN(2) == 0
	}
	if g.IntN(3) > 0 {
		in.Arguments["text"] = fmt.Sprintf("INC-%d", g.IntN(6))
	}
	return in
}

func (g gen) floor() model.Decision { return one(g, model.Allow, model.Allow, model.RequireApproval) }

func rounds(n int) int {
	if os.Getenv("AEGIS_LONG") != "" {
		return 40 * n
	}
	return n
}

// TestDenyNeverWidens adds a deny rule to random policies. No request may get
// more than before.
func TestDenyNeverWidens(t *testing.T) {
	t.Parallel()
	g := gen{rand.New(rand.NewPCG(1, 2))}
	narrower, unclear := 0, 0
	for range rounds(20_000) {
		d, deny := g.document(), g.rule(900)
		deny.Effect = string(model.Deny)
		before, after, floor := compiled(t, d), compiled(t, g.plus(d, deny)), g.floor()
		for range 8 {
			in := g.input()
			if g.IntN(20) == 0 {
				in.Used = nil
			}
			b, a := before.Evaluate(in, floor), after.Evaluate(in, floor)
			if a.Decision.Strictness() < b.Decision.Strictness() {
				t.Fatalf("%+v widens %+v to %+v\n%+v", deny, b, a, in)
			}
			if a.Decision != b.Decision {
				narrower++
			}
			if a.Reason == model.ReasonConditionUnclear {
				unclear++
			}
		}
	}
	if narrower < 1000 || unclear < 100 {
		t.Errorf("%d narrower and %d unclear decisions are too few", narrower, unclear)
	}
}

// TestOutlookPromisesTheMost compares what discovery says with what random
// requests get.
func TestOutlookPromisesTheMost(t *testing.T) {
	t.Parallel()
	g := gen{rand.New(rand.NewPCG(5, 6))}
	certain := 0
	for range rounds(20_000) {
		c, floor, in := compiled(t, g.document()), g.floor(), g.input()
		o, v := c.Outlook(in.AgentID, integration, target, floor), c.Evaluate(in, floor)
		if v.Decision.Strictness() < o.Decision.Strictness() {
			t.Fatalf("a possible call is hidden: %+v %+v", o, v)
		}
		if !o.Varies {
			certain++
			if o.Decision != v.Decision {
				t.Fatalf("the outlook is certain and wrong: %+v %+v", o, v)
			}
		}
	}
	if certain < 1000 {
		t.Errorf("only %d certain outlooks", certain)
	}
}

// TestLimitsCoverEveryCount checks that a request which needs no count is denied
// whatever the counts are, and that the counts it asks for are enough.
func TestLimitsCoverEveryCount(t *testing.T) {
	t.Parallel()
	g := gen{rand.New(rand.NewPCG(7, 8))}
	none := 0
	for range rounds(20_000) {
		c, floor, in := compiled(t, g.document()), g.floor(), g.input()
		full, limits := c.Evaluate(in, floor), c.Limits(in, floor)
		if limits == nil {
			none++
		}
		// Nobody counts more calls than the highest limit.
		counted := map[model.Window]int{}
		for w, n := range limits {
			counted[w] = min(in.Used[w], n)
		}
		in.Used = counted
		if got := c.Evaluate(in, floor); got.Decision != full.Decision || (limits != nil && !reflect.DeepEqual(got, full)) {
			t.Fatalf("with all counts %+v, with %v only %+v", full, limits, got)
		}
	}
	if none < 1000 {
		t.Errorf("only %d requests without a count", none)
	}
}

// TestCompareIsExact checks both directions: every request that is decided
// differently is reported, and every example is right for each value that it
// leaves out.
func TestCompareIsExact(t *testing.T) {
	t.Parallel()
	g := gen{rand.New(rand.NewPCG(3, 4))}
	all := map[string]Tool{target: tools(t)[target]}
	differs, same := 0, 0
	for range rounds(1500) {
		x := g.document()
		y := g.plus(x, g.rule(500))
		if g.IntN(2) == 0 {
			y = g.document()
		}
		before, after := compiled(t, x), compiled(t, y)
		all[target] = Tool{Minimum: g.floor(), Resource: all[target].Resource, Arguments: all[target].Arguments}
		have := map[string]bool{}
		changes := Compare(before, after, []uuid.UUID{agent, other, third}, []uuid.UUID{integration}, all)
		for _, c := range changes {
			for _, who := range c.Agents {
				key := fmt.Sprint(who, c.Before.Decision, c.After.Decision)
				if have[key] {
					t.Fatalf("reported twice: %+v", c)
				}
				have[key] = true
			}
			for range 20 {
				in := g.input()
				in.AgentID = one(g, c.Agents...)
				maps.Copy(in.Arguments, c.Example.Arguments)
				for _, name := range c.Example.Other {
					in.Arguments[name] = "INC-99"
				}
				for _, name := range c.Example.Absent {
					delete(in.Arguments, name)
				}
				in.Resource = in.Arguments["incident_id"].(string)
				maps.Copy(in.Used, c.Example.Calls)
				b, a := before.Evaluate(in, all[target].Minimum), after.Evaluate(in, all[target].Minimum)
				if b.Decision != c.Before.Decision || a.Decision != c.After.Decision {
					t.Fatalf("the example %+v of %+v is wrong for %+v: %+v %+v", c.Example, c, in, b, a)
				}
			}
		}
		for range 200 {
			in := g.input()
			b, a := before.Evaluate(in, all[target].Minimum).Decision, after.Evaluate(in, all[target].Minimum).Decision
			if b != a && !have[fmt.Sprint(in.AgentID, b, a)] {
				t.Fatalf("missed %s to %s for %+v\n%+v\n%+v", b, a, in, x.Rules, y.Rules)
			}
		}
		if len(changes) > 0 {
			differs++
		} else {
			same++
		}
	}
	if differs < 300 || same < 100 {
		t.Errorf("%d comparisons with and %d without a difference are too few", differs, same)
	}
}

// TestCompareStaysFast uses the largest policies: every member of a large group
// is a cell of its own because of a rule that names it.
func TestCompareStaysFast(t *testing.T) {
	groups, agents := map[string][]uuid.UUID{}, []uuid.UUID{}
	for i := range 200 {
		agents = append(agents, uuid.New())
		name := fmt.Sprintf("team-%02d", i%MaxGroups)
		groups[name] = append(groups[name], agents[i])
	}
	document := func(shift int) Document {
		d := v2(groups)
		for i := range MaxRules {
			r := with("conditional@1", model.Allow, target, fmt.Sprintf(`{"resource":{"equals":"INC-%d"},"arguments":{"version":{"at_most":%d}}}`, i+shift, i))
			r.ID, r.AgentID = fmt.Sprintf("rule-%03d", i), agents[i]
			if i%2 == 0 {
				r = grouped(r, fmt.Sprintf("team-%02d", i%MaxGroups))
			}
			d.Rules = append(d.Rules, r)
		}
		return d
	}
	before, after := compiled(t, document(0)), compiled(t, document(1))
	result := testing.Benchmark(func(b *testing.B) {
		for b.Loop() {
			if len(Compare(before, after, agents, []uuid.UUID{integration}, tools(t))) == 0 {
				b.Fatal("no difference")
			}
		}
	})
	t.Logf("%v", result)
	if result.NsPerOp() > 1e9 {
		t.Errorf("the comparison took %v", result)
	}
}
