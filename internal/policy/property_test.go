package policy

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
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

// input never has more calls in the last minute than in the last hour.
func (g gen) input() rules.Input {
	minute := g.IntN(4)
	in := rules.Input{AgentID: one(g, agent, other, third), IntegrationID: integration, Tool: target, Resource: fmt.Sprintf("INC-%d", g.IntN(6)),
		Used: map[model.Window]int{model.WindowMinute: minute, model.WindowHour: minute + g.IntN(3)}}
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
	none, some := 0, 0
	for range rounds(20_000) {
		c, floor, in := compiled(t, g.document()), g.floor(), g.input()
		want, asked := c.Evaluate(in, floor), false
		got, err := c.Decide(in, floor, func(most map[model.Window]int) (map[model.Window]int, error) {
			asked = true
			counted := map[model.Window]int{}
			for w, n := range most {
				counted[w] = min(in.Used[w], n) // Nobody counts more calls than the highest limit.
			}
			return counted, nil
		})
		if asked {
			some++
		} else {
			none++
			if got.Decision != want.Decision {
				t.Fatalf("without a count %+v, with all counts %+v", got, want)
			}
			in.Used = map[model.Window]int{model.WindowMinute: 0, model.WindowHour: 0}
			want = c.Evaluate(in, floor) // No limit is among the reasons.
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v, %v", got, want, err)
		}
	}
	if none < 1000 || some < 500 {
		t.Errorf("%d requests without and %d with a count are too few", none, some)
	}
}

// shape changes the schema of the number and the text of a tool, so that requests
// can have only some of the values that the rules name.
func (g gen) shape(tool Tool) Tool {
	n := func(n int64) *int64 { return &n }
	tool.Minimum, tool.Arguments = g.floor(), maps.Clone(tool.Arguments)
	number, text := tool.Arguments["version"], tool.Arguments["text"]
	switch g.IntN(6) {
	case 0:
		number.Least = n(3)
	case 1:
		number.Most = n(2)
	case 2:
		number.Most = n(-1)
	case 3:
		number.Enum = []any{int64(-1), int64(2), int64(5)}
	}
	if g.IntN(4) == 0 {
		text.Enum = []any{"INC-2", "INC-3", "INC-5"}
	}
	number.Required, text.Required = g.IntN(3) == 0, g.IntN(3) == 0
	tool.Arguments["version"], tool.Arguments["text"] = number, text
	return tool
}

// request makes a request that the schema of a tool accepts.
func (g gen) request(tool Tool) rules.Input {
	for {
		in, ok := g.input(), true
		for name, a := range tool.Arguments {
			v, given := in.Arguments[name]
			ok = ok && ((!given && !a.Required) || (given && a.accepts(v)))
		}
		if ok {
			return in
		}
	}
}

// stands reports whether an example stands for this request, given the rules
// that name its agent. A number stands for all numbers that the rules treat
// alike, and a text says for how many others it stands. A difference that depends
// on a count begins there and goes on until a limit ends it.
func (e *Example) stands(in rules.Input, applying []*ready) bool {
	answers := func(name string, v any) string {
		var out []byte
		for _, r := range applying {
			if c, tested := r.clause.Arguments[name]; tested {
				out = append(out, byte(c.Match(v)))
			}
			if c := r.clause.Resource; c != nil && name == "incident_id" {
				out = append(out, byte(c.Match(v)))
			}
		}
		return string(out)
	}
	for name, v := range e.Arguments {
		is := in.Arguments[name]
		if _, text := v.(string); is != v && (is == nil || answers(name, is) != answers(name, v) || (text && e.Alike[name] == 0)) {
			return false
		}
	}
	for _, name := range e.Absent {
		if _, given := in.Arguments[name]; given {
			return false
		}
	}
	for _, name := range e.Other {
		if v, given := in.Arguments[name]; !given || strings.Trim(answers(name, v), string([]byte{byte(rules.No)})) != "" {
			return false
		}
	}
	for w, n := range e.Calls {
		if in.Used[w] < n {
			return false
		}
	}
	return true
}

// TestCompareIsExact checks both directions: an example stands for every request
// that is decided differently, and it is right for each value that it leaves out.
func TestCompareIsExact(t *testing.T) {
	t.Parallel()
	g := gen{rand.New(rand.NewPCG(3, 4))}
	differs, same, more := 0, 0, 0
	for range rounds(1500) {
		x := g.document()
		y := g.plus(x, g.rule(500))
		if g.IntN(2) == 0 {
			y = g.document()
		}
		before, after, tool := compiled(t, x), compiled(t, y), g.shape(tools(t)[target])
		changes := Compare(before, after, []uuid.UUID{agent, other, third}, []uuid.UUID{integration}, map[string]Tool{target: tool})
		for _, c := range changes {
			if c.More {
				more++
			}
			for range 20 {
				in := g.request(tool)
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
				if _, matters := c.Example.Calls[model.WindowHour]; matters {
					in.Used[model.WindowMinute] = min(in.Used[model.WindowMinute], in.Used[model.WindowHour])
				}
				in.Used[model.WindowHour] = max(in.Used[model.WindowMinute], in.Used[model.WindowHour])
				for name, v := range c.Example.Arguments {
					if !tool.Arguments[name].accepts(v) {
						t.Fatalf("no request has the example %+v", c.Example)
					}
				}
				b, a := before.Evaluate(in, tool.Minimum), after.Evaluate(in, tool.Minimum)
				if b.Decision != c.Before.Decision || a.Decision != c.After.Decision {
					t.Fatalf("the example %+v of %+v is wrong for %+v: %+v %+v", c.Example, c, in, b, a)
				}
			}
		}
		for range 200 {
			in := g.request(tool)
			b, a := before.Evaluate(in, tool.Minimum).Decision, after.Evaluate(in, tool.Minimum).Decision
			applying := append(before.applying(in), after.applying(in)...)
			if b != a && !slices.ContainsFunc(changes, func(c Change) bool {
				return slices.Contains(c.Agents, in.AgentID) && c.Before.Decision == b && c.After.Decision == a && (c.More || c.Example.stands(in, applying))
			}) {
				t.Fatalf("missed %s to %s for %+v\n%+v\n%+v\n%+v", b, a, in, x.Rules, y.Rules, changes)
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
	t.Logf("%d changes with more than the examples", more)
}

// TestCompareStaysFast uses policies near all of their bounds. Each of them made
// the comparison slow in another way.
func TestCompareStaysFast(t *testing.T) {
	var agents []uuid.UUID
	for range 4000 {
		agents = append(agents, uuid.New())
	}
	groups := map[string][]uuid.UUID{}
	for i := range MaxGroups {
		groups[fmt.Sprintf("team-%02d", i)] = agents[MaxMembers*i/2 : MaxMembers*(i+2)/2]
	}
	numbers := func(from int) string {
		var out []string
		for i := range rules.MaxValues {
			out = append(out, fmt.Sprint(from+7*i))
		}
		return strings.Join(out, ",")
	}
	document := func(rs int, of func(i int) rules.Rule) Document {
		d := v2(groups)
		for i := range rs {
			r := of(i)
			r.ID = fmt.Sprintf("r-%03d", i)
			d.Rules = append(d.Rules, r)
		}
		return d
	}
	conditional := func(params string) rules.Rule { return with("conditional@1", model.Allow, target, params) }
	// Every member of a group is an agent of its own because of the rules that
	// name it.
	single := func(i int, r rules.Rule) rules.Rule { r.AgentID = agents[i]; return r }
	for _, x := range []struct {
		name string
		make func(shift int) Document
	}{
		{"many agents", func(shift int) Document {
			return document(MaxRules, func(i int) rules.Rule {
				r := single(i, conditional(fmt.Sprintf(`{"resource":{"equals":"INC-%d"},"arguments":{"version":{"at_most":%d}}}`, i+shift, i)))
				if i%2 == 0 {
					r = grouped(r, fmt.Sprintf("team-%02d", i%MaxGroups))
				}
				return r
			})
		}},
		{"long lists", func(shift int) Document {
			return document(180, func(i int) rules.Rule {
				if i < 80 {
					return grouped(conditional(`{"arguments":{"version":{"in":[`+numbers(10_000*i+shift)+`]}}}`), "team-00")
				}
				return single(i, rule("", model.Allow, target))
			})
		}},
		{"many kinds of requests", func(shift int) Document {
			return document(MaxRules, func(i int) rules.Rule {
				if i < 24 {
					return grouped(conditional(fmt.Sprintf(`{"resource":{"equals":"INC-%d"},"arguments":{"version":{"equals":%d}}}`, i, 10*i+shift)), "team-00")
				}
				return single(i%200, conditional(fmt.Sprintf(`{"arguments":{"urgent":{"equals":%v}}}`, i%3 == 0)))
			})
		}},
	} {
		t.Run(x.name, func(t *testing.T) {
			before, after := compiled(t, x.make(0)), compiled(t, x.make(1))
			begin := time.Now()
			changes := Compare(before, after, agents, []uuid.UUID{integration}, tools(t))
			took := time.Since(begin)
			open := 0
			for _, c := range changes {
				if c.Example == nil {
					open++
				}
			}
			t.Logf("%v for %d changes, %d not compared", took, len(changes), open)
			if len(changes) == 0 || took > 3*time.Second {
				t.Errorf("%d changes in %v", len(changes), took)
			}
		})
	}
}
