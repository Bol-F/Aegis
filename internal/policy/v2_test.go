package policy

import (
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy/rules"
)

var third = uuid.MustParse("44444444-4444-4444-8444-444444444444")

// tools are the two operations of the ticket connector and one with optional
// arguments of every type.
func tools(t testing.TB) map[string]Tool {
	t.Helper()
	out := map[string]Tool{}
	for name, in := range map[string]struct {
		minimum model.Decision
		schema  string
	}{
		"incident.get": {model.Allow, `{"required":["incident_id"],"properties":{"incident_id":{"type":"string","pattern":"^INC-[0-9]{1,10}$"}}}`},
		"incident.close": {model.RequireApproval, `{"required":["incident_id","expected_version","resolution"],"properties":{"incident_id":{"type":"string","pattern":"^INC-[0-9]{1,10}$"},
			"expected_version":{"type":"integer","minimum":1,"maximum":2147483647},"resolution":{"type":"string","enum":["resolved","duplicate"]}}}`},
		"case.rate":  {model.Allow, `{"required":["case_id"],"properties":{"case_id":{"type":"string"},"level":{"type":"integer","enum":[1,2,3]},"offset":{"type":"integer","maximum":-5}}}`},
		"note.write": {model.Allow, `{"required":["incident_id"],"properties":{"incident_id":{"type":"string"},"version":{"type":"integer"},"urgent":{"type":"boolean"},"text":{"type":"string","minLength":2,"maxLength":8}}}`},
	} {
		tool, err := DescribeTool(in.minimum, "incident_id", []byte(in.schema))
		if err != nil {
			t.Fatal(err)
		}
		out[name] = tool
	}
	return out
}

func references(t testing.TB) References {
	return References{Agents: map[uuid.UUID]bool{agent: true, other: true}, Integrations: map[uuid.UUID]bool{integration: true}, Tools: tools(t)}
}

func with(kind string, effect model.Decision, tool, params string) rules.Rule {
	r := rule("rule-one", effect, tool)
	r.Kind = kind
	if params != "" {
		r.Params = jsontext.Value(params)
	}
	return r
}

func grouped(r rules.Rule, group string) rules.Rule {
	r.AgentID, r.AgentGroup = uuid.Nil(), group
	return r
}

func v2(groups map[string][]uuid.UUID, rs ...rules.Rule) Document {
	if rs == nil {
		rs = []rules.Rule{}
	}
	return Document{Schema: Schema2, ID: "lab-policy", Groups: groups, Rules: rs}
}

// Evaluate answers with the counts that a request brings. A window that is
// missing was not counted.
func (c *Compiled) Evaluate(in rules.Input, floor model.Decision) Verdict {
	return decide(c.applying(in), in, floor)
}

func compiled(t testing.TB, d Document) *Compiled {
	t.Helper()
	content, digest, err := Encode(d)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Compile(content, digest, rules.BuiltIn())
	if err != nil {
		t.Fatalf("%v: %s", err, content)
	}
	return c
}

func TestDocumentVersionTwoIsChecked(t *testing.T) {
	const cond, lim, get, close, write = "conditional@1", "limit@1", "incident.get", "incident.close", "note.write"
	deny, allow, review := model.Deny, model.Allow, model.RequireApproval
	many := func(n int, each func(int) rules.Rule) (out []rules.Rule) {
		for i := range n {
			r := each(i)
			r.ID = fmt.Sprintf("rule-%03d", i)
			out = append(out, r)
		}
		return out
	}
	list := func(n int) string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf(`"INC-%d"`, i)
		}
		return `{"resource":{"in":[` + strings.Join(out, ",") + `]}}`
	}
	members := func(n int) (out []uuid.UUID) {
		for range n {
			out = append(out, uuid.New())
		}
		return out
	}
	groups := func(n int) map[string][]uuid.UUID {
		out := map[string][]uuid.UUID{}
		for i := range n {
			out[fmt.Sprintf("group-%02d", i)] = []uuid.UUID{agent}
		}
		return out
	}
	one := func(r rules.Rule) Document { return v2(nil, r) }
	cases := []struct {
		name string
		doc  Document
		want string // problems as "path code", empty if the document is valid
	}{
		{"values", one(with(cond, allow, get, `{"resource":{"in":["INC-1","INC-2"]}}`)), ""},
		{"one value", one(with(cond, deny, get, `{"resource":{"equals":"INC-1"}}`)), ""},
		{"range", one(with(cond, review, close, `{"arguments":{"expected_version":{"at_least":2,"at_most":2}}}`)), ""},
		{"truth value", one(with(cond, deny, write, `{"arguments":{"urgent":{"equals":false}}}`)), ""},
		{"resource under its own name", one(with(cond, allow, get, `{"arguments":{"incident_id":{"equals":"INC-1"}}}`)), ""},
		{"limit", one(with(lim, deny, get, `{"calls":1000,"per":"minute"}`)), ""},
		{"group", v2(map[string][]uuid.UUID{"triage": {agent, other}}, grouped(rule("rule-one", allow, get), "triage")), ""},
		{"empty group", v2(map[string][]uuid.UUID{"triage": {}}), ""},
		{"200 rules", v2(nil, many(200, func(i int) rules.Rule {
			r := rule("", deny, get)
			if i%2 == 0 {
				r.AgentID = other
			}
			return r
		})...), ""},

		{"no params", one(with(cond, allow, get, ``)), "rules[0].params invalid_value"},
		{"no condition", one(with(cond, allow, get, `{}`)), "rules[0].params invalid_value"},
		{"no condition in the list", one(with(cond, allow, get, `{"arguments":{}}`)), "rules[0].params invalid_value"},
		{"unknown member", one(with(cond, allow, get, `{"resource":{"equals":"INC-1"},"or":{}}`)), "rules[0].params invalid_value"},
		{"unknown operator", one(with(cond, allow, get, `{"resource":{"prefix":"INC-1"}}`)), "rules[0].params invalid_value"},
		{"two operators", one(with(cond, allow, get, `{"resource":{"equals":"INC-1","in":["INC-1"]}}`)), "rules[0].params.resource invalid_value"},
		{"no operator", one(with(cond, allow, get, `{"resource":{}}`)), "rules[0].params.resource invalid_value"},
		{"range over an enum", one(with(cond, deny, "case.rate", `{"arguments":{"level":{"at_least":3}}}`)), ""},
		{"range beside an enum", one(with(cond, deny, "case.rate", `{"arguments":{"level":{"at_least":10}}}`)), "rules[0].params.arguments.level impossible_value"},
		{"the resource twice", one(with(cond, deny, get, `{"resource":{"equals":"INC-1"},"arguments":{"incident_id":{"equals":"INC-2"}}}`)), "rules[0].params.arguments.incident_id invalid_value"},
		{"the resource by the name of its argument", one(with(cond, deny, get, `{"arguments":{"incident_id":{"equals":"INC-2"}}}`)), ""},
		{"limit that asks for a review", one(with(lim, review, get, `{"calls":1,"per":"hour"}`)), "rules[0].effect invalid_value"},
		{"empty list", one(with(cond, allow, get, `{"resource":{"in":[]}}`)), "rules[0].params.resource invalid_value"},
		{"repeated value", one(with(cond, allow, get, `{"resource":{"in":["INC-1","INC-1"]}}`)), "rules[0].params.resource invalid_value"},
		{"mixed types", one(with(cond, allow, get, `{"resource":{"in":["INC-1",1]}}`)), "rules[0].params.resource invalid_value"},
		{"mixed types, the last one fits", one(with(cond, allow, get, `{"resource":{"in":[1,"INC-1"]}}`)), "rules[0].params.resource invalid_value"},
		{"50 values", one(with(cond, allow, get, list(50))), ""},
		{"51 values", one(with(cond, allow, get, list(51))), "rules[0].params.resource invalid_value"},
		{"number for a resource", one(with(cond, allow, get, `{"resource":{"equals":1}}`)), "rules[0].params.resource invalid_value"},
		{"list as a value", one(with(cond, allow, get, `{"resource":{"equals":["INC-1"]}}`)), "rules[0].params.resource invalid_value"},
		{"fraction", one(with(cond, deny, close, `{"arguments":{"expected_version":{"equals":1.5}}}`)), "rules[0].params.arguments.expected_version invalid_value"},
		{"other form of a whole number", one(with(cond, deny, close, `{"arguments":{"expected_version":{"equals":1.0}}}`)), "rules[0].params.arguments.expected_version invalid_value"},
		{"number that JSON rounds", one(with(cond, deny, write, `{"arguments":{"version":{"equals":9007199254740993}}}`)), "rules[0].params.arguments.version invalid_value"},
		{"end that JSON rounds", one(with(cond, deny, write, `{"arguments":{"version":{"at_most":9007199254740993}}}`)), "rules[0].params.arguments.version invalid_value"},
		{"range of texts", one(with(cond, deny, write, `{"arguments":{"version":{"at_least":"1"}}}`)), "rules[0].params.arguments.version invalid_value"},
		{"empty range", one(with(cond, deny, write, `{"arguments":{"version":{"at_least":3,"at_most":2}}}`)), "rules[0].params.arguments.version invalid_value"},
		{"text with NUL", one(with(cond, deny, write, `{"arguments":{"text":{"equals":"a\u0000"}}}`)), "rules[0].params.arguments.text invalid_value"},

		{"typing error in the resource", one(with(cond, deny, get, `{"resource":{"equals":"INC1042"}}`)), "rules[0].params.resource impossible_value"},
		{"one of the values is impossible", one(with(cond, deny, get, `{"resource":{"in":["INC-1","inc-2"]}}`)), "rules[0].params.resource impossible_value"},
		{"typing error in a choice", one(with(cond, deny, close, `{"arguments":{"resolution":{"equals":"duplicated"}}}`)), "rules[0].params.arguments.resolution impossible_value"},
		{"below the range", one(with(cond, deny, close, `{"arguments":{"expected_version":{"equals":0}}}`)), "rules[0].params.arguments.expected_version impossible_value"},
		{"range below the range", one(with(cond, deny, close, `{"arguments":{"expected_version":{"at_most":0}}}`)), "rules[0].params.arguments.expected_version impossible_value"},
		{"range above the range", one(with(cond, deny, close, `{"arguments":{"expected_version":{"at_least":2147483648}}}`)), "rules[0].params.arguments.expected_version impossible_value"},
		{"too short", one(with(cond, deny, write, `{"arguments":{"text":{"equals":"a"}}}`)), "rules[0].params.arguments.text impossible_value"},
		{"too long", one(with(cond, deny, write, `{"arguments":{"text":{"equals":"123456789"}}}`)), "rules[0].params.arguments.text impossible_value"},
		{"unknown argument", one(with(cond, deny, get, `{"arguments":{"incident":{"equals":"INC-1"}}}`)), "rules[0].params.arguments.incident unknown_argument"},
		{"another type", one(with(cond, deny, close, `{"arguments":{"expected_version":{"equals":"1"}}}`)), "rules[0].params.arguments.expected_version invalid_value"},
		{"range of a text", one(with(cond, deny, close, `{"arguments":{"resolution":{"at_least":1}}}`)), "rules[0].params.arguments.resolution invalid_value"},

		{"limit that allows", one(with(lim, allow, get, `{"calls":1,"per":"hour"}`)), "rules[0].effect invalid_value"},
		{"limit with an unknown effect", one(with(lim, "maybe", get, `{"calls":1,"per":"hour"}`)), "rules[0].effect invalid_value"},
		{"no calls", one(with(lim, deny, get, `{"calls":0,"per":"hour"}`)), "rules[0].params invalid_value"},
		{"too many calls", one(with(lim, deny, get, `{"calls":1001,"per":"hour"}`)), "rules[0].params invalid_value"},
		{"per day", one(with(lim, deny, get, `{"calls":1,"per":"day"}`)), "rules[0].params invalid_value"},
		{"no window", one(with(lim, deny, get, `{"calls":1}`)), "rules[0].params invalid_value"},

		{"unknown group", v2(nil, grouped(rule("rule-one", allow, get), "triage")), "rules[0].agent_group unknown_group"},
		{"agent and group", v2(map[string][]uuid.UUID{"triage": {agent}}, func() rules.Rule { r := rule("rule-one", allow, get); r.AgentGroup = "triage"; return r }()), "rules[0].agent_group invalid_value"},
		{"neither", v2(nil, grouped(rule("rule-one", allow, get), "")), "rules[0].agent_id unknown_agent"},
		{"unknown agent in a group", v2(map[string][]uuid.UUID{"triage": {agent, third}}), "groups.triage unknown_agent"},
		{"agent twice in a group", v2(map[string][]uuid.UUID{"triage": {agent, agent}}), "groups.triage duplicate_agent"},
		{"group name", v2(map[string][]uuid.UUID{"Triage": {agent}}), "groups.Triage invalid_value"},
		{"20 groups", v2(groups(20)), ""},
		{"21 groups", v2(groups(21)), "groups invalid_value"},
		{"201 members", v2(map[string][]uuid.UUID{"triage": members(201)}), "groups.triage invalid_value, groups.triage unknown_agent"},
		{"201 rules", v2(nil, many(201, func(int) rules.Rule { return rule("", deny, get) })...), "rules invalid_value"},
		{"101 rules for one agent and tool", v2(map[string][]uuid.UUID{"triage": {agent}}, many(101, func(i int) rules.Rule {
			if i%2 == 0 {
				return grouped(rule("", deny, get), "triage")
			}
			return rule("", deny, get)
		})...), "rules[100].tool too_many_for_one_tool"},
		{"too large", v2(nil, many(200, func(i int) rules.Rule {
			r := with(cond, allow, get, list(50))
			if i%2 == 0 {
				r.AgentID = other
			}
			return r
		})...), "document too_large"},

		{"groups in version one", Document{Schema: Schema, ID: "lab-policy", Groups: map[string][]uuid.UUID{}, Rules: []rules.Rule{}}, "groups invalid_value"},
		{"group rule in version one", Document{Schema: Schema, ID: "lab-policy", Rules: []rules.Rule{grouped(rule("rule-one", allow, get), "triage")}}, "rules[0].agent_group invalid_value"},
		{"condition in version one", Document{Schema: Schema, ID: "lab-policy", Rules: []rules.Rule{with(cond, allow, get, `{"resource":{"equals":"INC-1"}}`)}}, "rules[0].kind unknown_kind"},
		{"limit in version one", Document{Schema: Schema, ID: "lab-policy", Rules: []rules.Rule{with(lim, deny, get, `{"calls":1,"per":"hour"}`)}}, "rules[0].kind unknown_kind"},
		{"101 rules in version one", Document{Schema: Schema, ID: "lab-policy", Rules: many(101, func(int) rules.Rule { return rule("", deny, get) })}, "rules invalid_value"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			found := Check(c.doc, rules.BuiltIn(), references(t))
			got := make([]string, len(found))
			for i, p := range found {
				got[i] = p.Path + " " + p.Code
			}
			if s := strings.Join(got, ", "); s != c.want {
				t.Fatalf("got %q, want %q", s, c.want)
			}
			// Whatever was published can be evaluated.
			if c.want == "" {
				compiled(t, c.doc)
			}
		})
	}
}

// TestKindsOfReleasedVersions fails if a released version of the document gets
// another kind. An older binary could not evaluate a document that it claims to
// read, so a new kind needs a new version.
func TestKindsOfReleasedVersions(t *testing.T) {
	for number, want := range map[int]string{1: "exact", 2: "conditional@1 exact limit@1"} {
		var got []string
		for _, name := range []string{"conditional@1", "exact", "limit@1"} {
			if _, ok := rules.BuiltIn().Lookup(name, number); ok {
				got = append(got, name)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("version %d knows %v", number, got)
		}
	}
	if len(versions) != 2 {
		t.Errorf("%d versions", len(versions))
	}
}

// TestVersionOneKeepsItsBytes pins the encoding, because installations store the
// digest and approvals are bound to the revision.
func TestVersionOneKeepsItsBytes(t *testing.T) {
	content, digest, err := Encode(Document{Schema: Schema, ID: "lab-policy", Rules: []rules.Rule{rule("block-close", model.Deny, "incident.close")}})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"id":"lab-policy","rules":[{"agent_id":"11111111-1111-4111-8111-111111111111","effect":"deny","id":"block-close","integration_id":"33333333-3333-4333-8333-333333333333","kind":"exact","reason":"test_reason","tool":"incident.close"}],"schema":"policy/v1"}`
	if string(content) != want || digest != "818d58969d95a5474980df20be956239ff828946b49160cdd87d62bb305d40bc" {
		t.Fatalf("%s %s", digest, content)
	}
}

func TestConditionsDecide(t *testing.T) {
	allow, deny, review, get := model.Allow, model.Deny, model.RequireApproval, "note.write"
	named := func(id string, r rules.Rule) rules.Rule {
		r.ID, r.Reason = id, strings.ReplaceAll(id, "-", "_")
		return r
	}
	mine := named("only-mine", with("conditional@1", allow, get, `{"resource":{"in":["INC-1","INC-2"]}}`))
	urgent := named("no-urgent", with("conditional@1", deny, get, `{"arguments":{"urgent":{"equals":true}}}`))
	old := named("old-reviewed", with("conditional@1", review, get, `{"arguments":{"version":{"at_least":3,"at_most":5}}}`))
	hourly := named("hourly", with("limit@1", deny, get, `{"calls":2,"per":"hour"}`))
	all := named("all-allowed", rule("", allow, get))
	reviewed := named("all-reviewed", rule("", review, get))
	hour := func(n int) map[model.Window]int { return map[model.Window]int{model.WindowHour: n} }
	cases := []struct {
		name  string
		rules []rules.Rule
		args  map[string]any
		used  map[model.Window]int
		want  string // decision, reason and matched rules
	}{
		{"listed", []rules.Rule{mine}, map[string]any{"incident_id": "INC-2"}, nil, "allow only_mine [only-mine]"},
		{"not listed", []rules.Rule{mine}, map[string]any{"incident_id": "INC-3"}, nil, "deny no_grant []"},
		{"other spelling", []rules.Rule{mine}, map[string]any{"incident_id": "INC-02"}, nil, "deny no_grant []"},
		{"arguments not known", []rules.Rule{mine}, nil, nil, "deny no_grant []"},
		{"in the range", []rules.Rule{all, old}, map[string]any{"incident_id": "INC-1", "version": 5}, nil, "require_approval old_reviewed [old-reviewed all-allowed]"},
		{"every integer type", []rules.Rule{all, old}, map[string]any{"incident_id": "INC-1", "version": int32(3)}, nil, "require_approval old_reviewed [old-reviewed all-allowed]"},
		{"above the range", []rules.Rule{all, old}, map[string]any{"incident_id": "INC-1", "version": int64(6)}, nil, "allow all_allowed [all-allowed]"},
		{"below the range", []rules.Rule{all, old}, map[string]any{"incident_id": "INC-1", "version": 2}, nil, "allow all_allowed [all-allowed]"},
		{"deny wins", []rules.Rule{all, reviewed, urgent}, map[string]any{"incident_id": "INC-1", "urgent": true}, nil, "deny no_urgent [no-urgent all-allowed all-reviewed]"},
		{"absent argument of a deny", []rules.Rule{all, urgent}, map[string]any{"incident_id": "INC-1"}, nil, "deny condition_unclear [no-urgent all-allowed]"},
		{"absent argument of a review", []rules.Rule{all, old}, map[string]any{"incident_id": "INC-1"}, nil, "deny condition_unclear [old-reviewed all-allowed]"},
		{"unclear review beside a certain one", []rules.Rule{reviewed, old}, map[string]any{"incident_id": "INC-1"}, nil, "require_approval all_reviewed [all-reviewed]"},
		{"unclear deny beside a certain review", []rules.Rule{reviewed, urgent}, map[string]any{"incident_id": "INC-1"}, nil, "deny condition_unclear [no-urgent all-reviewed]"},
		{"unclear deny without a grant", []rules.Rule{urgent}, map[string]any{"incident_id": "INC-1"}, nil, "deny no_grant []"},
		{"value of another type", []rules.Rule{all, urgent}, map[string]any{"incident_id": "INC-1", "urgent": "true"}, nil, "deny condition_unclear [no-urgent all-allowed]"},
		{"fraction from a store", []rules.Rule{all, old}, map[string]any{"incident_id": "INC-1", "version": 4.0}, nil, "deny condition_unclear [old-reviewed all-allowed]"},
		{"below the limit", []rules.Rule{all, hourly}, map[string]any{"incident_id": "INC-1"}, hour(1), "allow all_allowed [all-allowed]"},
		{"at the limit", []rules.Rule{all, hourly}, map[string]any{"incident_id": "INC-1"}, hour(2), "deny hourly [hourly all-allowed]"},
		{"nobody counted", []rules.Rule{all, hourly}, map[string]any{"incident_id": "INC-1"}, nil, "deny condition_unclear [hourly all-allowed]"},
		{"another window counted", []rules.Rule{all, hourly}, map[string]any{"incident_id": "INC-1"}, map[model.Window]int{model.WindowMinute: 0}, "deny condition_unclear [hourly all-allowed]"},
		{"denied anyway, so the limit is not named", []rules.Rule{mine, hourly}, map[string]any{"incident_id": "INC-3"}, nil, "deny no_grant []"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resource, _ := c.args["incident_id"].(string)
			in := rules.Input{AgentID: agent, IntegrationID: integration, Tool: get, Resource: resource, Arguments: c.args, Used: c.used}
			v := compiled(t, v2(nil, c.rules...)).Evaluate(in, allow)
			if got := fmt.Sprint(v.Decision, " ", v.Reason, " ", v.Matched); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestGroupsNameTheirMembers(t *testing.T) {
	c := compiled(t, v2(map[string][]uuid.UUID{"triage": {agent, other}, "night": {third}},
		grouped(rule("triage-reads", model.Allow, "incident.get"), "triage"), grouped(func() rules.Rule { r := rule("night-blocked", model.Deny, "incident.get"); return r }(), "night")))
	for id, want := range map[uuid.UUID]model.Reason{agent: "allow", other: "allow", third: "deny", uuid.New(): "deny", uuid.Nil(): "deny"} {
		if v := c.Evaluate(rules.Input{AgentID: id, IntegrationID: integration, Tool: "incident.get", Arguments: map[string]any{}}, model.Allow); string(v.Decision) != string(want) {
			t.Errorf("%s: %+v", id, v)
		}
	}
}

func TestLimitsAreCountedOnlyIfTheyMatter(t *testing.T) {
	get := "incident.get"
	limit := func(id, params string) rules.Rule { r := with("limit@1", model.Deny, get, params); r.ID = id; return r }
	allowed := with("conditional@1", model.Allow, get, `{"resource":{"equals":"INC-1"}}`)
	c := compiled(t, v2(nil, allowed, limit("hourly", `{"calls":20,"per":"hour"}`), limit("daily", `{"calls":7,"per":"hour"}`), limit("burst", `{"calls":3,"per":"minute"}`)))
	in := func(id string) rules.Input {
		return rules.Input{AgentID: agent, IntegrationID: integration, Tool: get, Resource: id, Arguments: map[string]any{"incident_id": id}}
	}
	stranger := in("INC-1")
	stranger.AgentID = other
	for _, x := range []struct {
		name string
		in   rules.Input
		used map[model.Window]int
		want string // what was counted, and the verdict
	}{
		{"nothing used", in("INC-1"), map[model.Window]int{"hour": 0, "minute": 0}, "map[hour:20 minute:3] allow test_reason [rule-one]"},
		{"used up", in("INC-1"), map[model.Window]int{"hour": 7, "minute": 0}, "map[hour:20 minute:3] deny test_reason [daily rule-one]"},
		{"one window missing", in("INC-1"), map[model.Window]int{"hour": 0}, "map[hour:20 minute:3] deny condition_unclear [burst rule-one]"},
		{"denied anyway", in("INC-2"), nil, "map[] deny no_grant []"},
		{"another agent", stranger, nil, "map[] deny no_grant []"},
	} {
		asked := map[model.Window]int{}
		v, err := c.Decide(x.in, model.Allow, func(most map[model.Window]int) (map[model.Window]int, error) { asked = most; return x.used, nil })
		if got := fmt.Sprint(asked, " ", v.Decision, " ", v.Reason, " ", v.Matched); err != nil || got != x.want {
			t.Errorf("%s: got %s, want %s, %v", x.name, got, x.want, err)
		}
	}
	lost := errors.New("lost")
	if v, err := c.Decide(in("INC-1"), model.Allow, func(map[model.Window]int) (map[model.Window]int, error) { return nil, lost }); err != lost || v.Decision != model.Deny {
		t.Errorf("a failed count: %+v %v", v, err)
	}
}

// TestUnclearRuleIsNamed leaves out an argument that a stricter rule tests. The
// answer names that rule, and not a limit that nobody counted.
func TestUnclearRuleIsNamed(t *testing.T) {
	const write = "note.write"
	named := func(id string, r rules.Rule) rules.Rule { r.ID = id; return r }
	in := rules.Input{AgentID: agent, IntegrationID: integration, Tool: write, Resource: "INC-1", Arguments: map[string]any{"incident_id": "INC-1"}}
	for _, effect := range []model.Decision{model.Deny, model.RequireApproval} {
		c := compiled(t, v2(nil, named("all-allowed", rule("x", model.Allow, write)), named("a-limit", with("limit@1", model.Deny, write, `{"calls":1,"per":"hour"}`)),
			named("urgent-ones", with("conditional@1", effect, write, `{"arguments":{"urgent":{"equals":true}}}`))))
		v, err := c.Decide(in, model.Allow, func(map[model.Window]int) (map[model.Window]int, error) {
			t.Error("counted for a request that is denied anyway")
			return map[model.Window]int{"hour": 1}, nil
		})
		if got := fmt.Sprint(v.Decision, " ", v.Reason, " ", v.Matched); err != nil || got != "deny condition_unclear [urgent-ones all-allowed]" {
			t.Errorf("%s: %s %v", effect, got, err)
		}
	}
}

func TestOutlook(t *testing.T) {
	tool := "note.write"
	some := func(id string, effect model.Decision) rules.Rule {
		r := with("conditional@1", effect, tool, `{"resource":{"equals":"INC-1"}}`)
		r.ID = id
		return r
	}
	all := func(id string, effect model.Decision) rules.Rule { return rule(id, effect, tool) }
	limit := with("limit@1", model.Deny, tool, `{"calls":1,"per":"hour"}`)
	limit.ID = "hourly"
	allow, review, deny := model.Allow, model.RequireApproval, model.Deny
	cases := []struct {
		name  string
		rules []rules.Rule
		floor model.Decision
		want  string // decision, rule and whether it varies
	}{
		{"nothing", nil, allow, "deny  false"},
		{"only a limit", []rules.Rule{limit}, allow, "deny  false"},
		{"only a deny for some", []rules.Rule{some("some-denied", deny)}, allow, "deny  false"},
		{"allow for some", []rules.Rule{some("some-allowed", allow)}, allow, "allow some-allowed true"},
		{"allow for all and for some", []rules.Rule{some("some-allowed", allow), all("z-allowed", allow)}, allow, "allow z-allowed false"},
		{"allow with a limit", []rules.Rule{all("all-allowed", allow), limit}, allow, "allow all-allowed true"},
		{"review for some", []rules.Rule{all("all-allowed", allow), some("some-reviewed", review)}, allow, "allow all-allowed true"},
		{"only review for some", []rules.Rule{some("some-reviewed", review)}, allow, "require_approval some-reviewed true"},
		{"review for all beside an allow for some", []rules.Rule{all("all-reviewed", review), some("some-allowed", allow)}, allow, "require_approval all-reviewed false"},
		{"deny for all", []rules.Rule{all("all-denied", deny), some("some-allowed", allow), limit}, allow, "deny all-denied false"},
		{"allow below the floor", []rules.Rule{all("all-allowed", allow), limit}, review, "deny all-allowed false"},
		{"allow for some below the floor", []rules.Rule{some("some-allowed", allow)}, review, "deny some-allowed false"},
		{"review for some beside an allow below the floor", []rules.Rule{all("all-allowed", allow), some("some-reviewed", review)}, review, "require_approval some-reviewed true"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := compiled(t, v2(nil, c.rules...)).Outlook(agent, integration, tool, c.floor)
			if got := fmt.Sprint(o.Decision, " ", o.Rule, " ", o.Varies); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestCompareExplainsTheDifference(t *testing.T) {
	const get, close = "incident.get", "incident.close"
	allow, deny, review := model.Allow, model.Deny, model.RequireApproval
	list := func(ids ...string) rules.Rule {
		return with("conditional@1", allow, get, `{"resource":{"in":["`+strings.Join(ids, `","`)+`"]}}`)
	}
	triage := func(ids ...uuid.UUID) Document {
		return v2(map[string][]uuid.UUID{"triage": ids}, grouped(rule("reads", allow, get), "triage"))
	}
	limit := func(calls int, per string) rules.Rule {
		l := with("limit@1", deny, get, fmt.Sprintf(`{"calls":%d,"per":%q}`, calls, per))
		l.ID = per
		return l
	}
	reads, left := rule("reads", allow, get), rule("left-over", allow, get)
	rate := func(params string) Document { return v2(nil, with("conditional@1", allow, "case.rate", params)) }
	cases := []struct {
		name          string
		before, after Document
		want          []string
	}{
		{"nothing", v2(nil, list("INC-1")), v2(nil, list("INC-1")), nil},
		{"only the order of the values", v2(nil, list("INC-1", "INC-2")), v2(nil, list("INC-2", "INC-1")), nil},
		{"only the ID", v2(nil, rule("one", allow, get)), v2(nil, rule("two", allow, get)), nil},
		{"one more value", v2(nil, list("INC-1")), v2(nil, list("INC-1", "INC-2")), []string{"get deny>allow incident_id=INC-2"}},
		{"three more values", v2(nil, list("INC-1")), v2(nil, list("INC-1", "INC-2", "INC-3", "INC-4")), []string{"get deny>allow incident_id=INC-2+2"}},
		{"one more value and every other", v2(nil, list("INC-1")), v2(nil, list("INC-1", "INC-2"), left), []string{"get deny>allow other incident_id", "get deny>allow incident_id=INC-2"}},
		{"one more value and a higher limit", v2(nil, list("INC-1"), limit(20, "hour")), v2(nil, list("INC-1", "INC-2"), limit(50, "hour")),
			[]string{"get deny>allow incident_id=INC-1 hour=20", "get deny>allow incident_id=INC-2 hour=0"}},
		{"one more value and no limit", v2(nil, list("INC-1"), limit(20, "hour")), v2(nil, list("INC-1", "INC-2")),
			[]string{"get deny>allow incident_id=INC-1 hour=20", "get deny>allow incident_id=INC-2"}},
		{"one value less", v2(nil, list("INC-1", "INC-2")), v2(nil, list("INC-1")), []string{"get allow>deny incident_id=INC-2"}},
		{"conditions lost", v2(nil, list("INC-1")), v2(nil, rule("rule-one", allow, get)), []string{"get deny>allow other incident_id"}},
		{"another value", v2(nil, list("INC-1")), v2(nil, list("INC-2")), []string{"get allow>deny incident_id=INC-1", "get deny>allow incident_id=INC-2"}},
		{"higher limit", v2(nil, reads, limit(20, "hour")), v2(nil, reads, limit(50, "hour")), []string{"get deny>allow hour=20"}},
		{"limit removed", v2(nil, reads, limit(20, "hour")), v2(nil, reads), []string{"get deny>allow hour=20"}},
		{"limit added", v2(nil, reads), v2(nil, reads, limit(20, "hour")), []string{"get allow>deny hour=20"}},
		{"a permission with a limit", v2(nil), v2(nil, reads, limit(20, "hour")), []string{"get deny>allow hour=0"}},
		// Whoever made 20 calls in a minute made them in the last hour as well.
		{"the same calls in an hour", v2(nil, reads, limit(20, "minute")), v2(nil, reads, limit(20, "hour")), []string{"get allow>deny minute=0 hour=20"}},
		{"a limit that never decided", v2(nil, reads, limit(10, "hour"), limit(20, "minute")), v2(nil, reads, limit(10, "hour")), nil},
		{"a limit for the minute as well", v2(nil, reads, limit(10, "hour")), v2(nil, reads, limit(10, "hour"), limit(5, "minute")), []string{"get allow>deny minute=5 hour=5"}},
		{"member added", triage(agent), triage(agent, other), []string{"get deny>allow"}},
		{"both members lose access", triage(agent, other), v2(nil), []string{"get allow>deny for 2"}},
		{"range", v2(nil, with("conditional@1", review, close, `{"arguments":{"expected_version":{"at_most":5}}}`)), v2(nil, with("conditional@1", review, close, `{"arguments":{"expected_version":{"at_most":7}}}`)),
			[]string{"close deny>require_approval expected_version=6+1"}},
		{"numbers that no request has", v2(nil), rate(`{"arguments":{"offset":{"at_most":-3}}}`), []string{"rate deny>allow offset=-5+9007199254740987"}},
		{"an argument that does not matter is left out", v2(nil, with("conditional@1", review, close, `{"resource":{"equals":"INC-1"}}`)),
			v2(nil, with("conditional@1", review, close, `{"resource":{"equals":"INC-1"}}`), func() rules.Rule {
				r := with("conditional@1", deny, close, `{"arguments":{"resolution":{"equals":"duplicate"}}}`)
				r.ID = "no-duplicates"
				return r
			}()), []string{"close require_approval>deny incident_id=INC-1 resolution=duplicate"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, d := range Compare(compiled(t, c.before), compiled(t, c.after), []uuid.UUID{agent, other}, []uuid.UUID{integration}, tools(t)) {
				if d.Widens() != (d.After.Decision.Strictness() < d.Before.Decision.Strictness()) || d.More {
					t.Errorf("%+v", d)
				}
				got = append(got, inShort(d))
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

// TestCompareReadsEverySchema covers what a schema may say in more than one way,
// and an argument for which no request can be made up.
func TestCompareReadsEverySchema(t *testing.T) {
	const tool = "case.odd"
	when := func(params string) *Compiled {
		return compiled(t, v2(nil, with("conditional@1", model.Allow, tool, `{"arguments":`+params+`}`)))
	}
	all, none := compiled(t, v2(nil, rule("rule-one", model.Allow, tool))), compiled(t, v2(nil))
	for _, x := range []struct {
		name, n       string // the schema of the argument n
		required      bool
		before, after *Compiled
		want          string
	}{
		{"a listed number in another spelling", `"type":"integer","enum":[1,2.0,3e0]`, true, when(`{"n":{"equals":1}}`), all, "[odd deny>allow n=2+1]"},
		{"both truth values", `"type":"boolean"`, false, none, when(`{"n":{"in":[true,false]}}`), "[odd deny>allow n=false+1]"},
		{"one truth value", `"type":"boolean"`, false, none, when(`{"n":{"equals":true}}`), "[odd deny>allow n=true]"},
		{"the largest number", `"type":"integer"`, true, all, when(`{"n":{"at_most":9007199254740992}}`), "[]"},
		{"the smallest number", `"type":"integer"`, true, all, when(`{"n":{"at_least":-9007199254740992}}`), "[]"},
		{"one more number", `"type":"integer","minimum":0`, true, when(`{"n":{"at_most":5}}`), when(`{"n":{"at_most":6}}`), "[odd deny>allow n=6]"},
		{"many more numbers", `"type":"integer","minimum":0`, true, when(`{"n":{"at_most":5}}`), when(`{"n":{"at_most":2147483647}}`), "[odd deny>allow n=6+2147483641]"},
		{"listed numbers", `"type":"integer"`, true, when(`{"n":{"equals":1}}`), when(`{"n":{"in":[1,2,3,40]}}`), "[odd deny>allow n=2+2]"},
		{"every number but one", `"type":"integer"`, true, when(`{"n":{"equals":1}}`), all, "[odd deny>allow n=0+9007199254740991]"},
	} {
		required := ""
		if x.required {
			required = `"required":["n"],`
		}
		described, err := DescribeTool(model.Allow, "", []byte(`{`+required+`"properties":{"n":{`+x.n+`}}}`))
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, d := range Compare(x.before, x.after, []uuid.UUID{agent}, []uuid.UUID{integration}, map[string]Tool{tool: described}) {
			got = append(got, inShort(d))
		}
		if fmt.Sprint(got) != x.want {
			t.Errorf("%s: got %v, want %s", x.name, got, x.want)
		}
	}

	// The active policy was right when it was published, but the tool has changed
	// since. Nobody may call this unchanged, even if no request can be made up.
	for name, a := range map[string]Argument{"a condition of another type": {Type: "integer", Required: true}, "no possible value": {Type: "integer", Required: true, Enum: []any{nil}}} {
		changes := Compare(when(`{"n":{"equals":"high"}}`), all, []uuid.UUID{agent}, []uuid.UUID{integration}, map[string]Tool{tool: {Minimum: model.Allow, Arguments: map[string]Argument{"n": a}}})
		if len(changes) != 1 || !changes[0].Widens() || (changes[0].Example == nil) != (a.Enum != nil) {
			t.Errorf("%s: %+v", name, changes)
		}
	}
}

// TestAlikeCountsEveryValue compares the count of values that an example stands
// for with all values of a small range.
func TestAlikeCountsEveryValue(t *testing.T) {
	g := gen{rand.New(rand.NewPCG(11, 12))}
	several := 0
	for range rounds(3000) {
		least := int64(g.IntN(8) - 4)
		most := least + int64(g.IntN(14))
		a := Argument{Type: "integer", Required: true, Least: &least, Most: &most}
		if g.IntN(4) == 0 {
			a.Enum = []any{least, least + 1, least + 5, most}
			slices.SortFunc(a.Enum, func(a, b any) int { return cmp.Compare(a.(int64), b.(int64)) })
			a.Enum = slices.Compact(a.Enum)
		}
		var conditions []rules.Condition
		for range 1 + g.IntN(3) {
			clause := compiled(t, v2(nil, with("conditional@1", model.Allow, target, `{"arguments":{"version":`+g.condition("number")+`}}`))).rules[0].clause
			conditions = append(conditions, clause.Arguments["version"])
		}
		answers := func(v any) string {
			var out []byte
			for _, c := range conditions {
				out = append(out, byte(c.Match(v)))
			}
			return string(out)
		}
		want := map[string]int{}
		for n := least - 3; n <= most+3; n++ {
			if a.accepts(n) {
				want[answers(n)]++
			}
		}
		values, alike := distinct(a, candidates(a, conditions), conditions)
		for i, v := range values {
			if want[answers(v)] != alike[i]+1 {
				t.Fatalf("%v stands for %d more, want %d in all: %+v from %d to %d, %v", v, alike[i], want[answers(v)], conditions, least, most, a.Enum)
			}
			if alike[i] > 1 {
				several++
			}
		}
		if len(values) != len(want) {
			t.Fatalf("%d of %d ways to answer: %+v from %d to %d", len(values), len(want), conditions, least, most)
		}
	}
	if several < 1000 {
		t.Errorf("only %d values stand for several others", several)
	}
}

// inShort names the last part of the tool, the decisions, the example and, if it
// is not one, the number of agents.
func inShort(d Change) string {
	_, tool, _ := strings.Cut(d.Tool, ".")
	out := fmt.Sprintf("%s %s>%s", tool, d.Before.Decision, d.After.Decision)
	for _, name := range d.Example.Other {
		out += " other " + name
	}
	for _, name := range d.Example.Absent {
		out += " no " + name
	}
	for _, name := range slices.Sorted(maps.Keys(d.Example.Arguments)) {
		out += fmt.Sprintf(" %s=%v", name, d.Example.Arguments[name])
		if n := d.Example.Alike[name]; n > 0 {
			out += fmt.Sprintf("+%d", n)
		}
	}
	for _, w := range []model.Window{model.WindowMinute, model.WindowHour} {
		if n, matters := d.Example.Calls[w]; matters {
			out += fmt.Sprintf(" %s=%d", w, n)
		}
	}
	if n := len(d.Agents); n != 1 {
		out += fmt.Sprintf(" for %d", n)
	}
	return out
}

// TestCompareSaysWhatItLeavesOut changes more kinds of requests than examples are
// given.
func TestCompareSaysWhatItLeavesOut(t *testing.T) {
	document := func(shift int) *Compiled {
		d := v2(nil)
		for i := range 2 * maxWays {
			r := with("conditional@1", model.Allow, "incident.get", fmt.Sprintf(`{"resource":{"equals":"INC-%d"}}`, i+shift))
			r.ID = fmt.Sprintf("rule-%02d", i)
			d.Rules = append(d.Rules, r)
		}
		return compiled(t, d)
	}
	got := map[string][]bool{}
	for _, d := range Compare(document(0), document(100), []uuid.UUID{agent}, []uuid.UUID{integration}, tools(t)) {
		way := fmt.Sprintf("%s>%s", d.Before.Decision, d.After.Decision)
		got[way] = append(got[way], d.More)
	}
	want := []bool{false, false, false, false, true}
	if len(got) != 2 || !slices.Equal(got["allow>deny"], want) || !slices.Equal(got["deny>allow"], want) {
		t.Fatalf("%v", got)
	}
}

// TestCompareGivesUpOnTheSafeSide needs more kinds of requests than Compare
// looks at.
func TestCompareGivesUpOnTheSafeSide(t *testing.T) {
	schema, params := []string{}, []string{}
	for i := range 13 {
		schema = append(schema, fmt.Sprintf(`"flag_%d":{"type":"boolean"}`, i))
		params = append(params, fmt.Sprintf(`"flag_%d":{"equals":true}`, i))
	}
	wide, err := DescribeTool(model.Allow, "id", []byte(`{"required":["id"],"properties":{"id":{"type":"string"},`+strings.Join(schema, ",")+`}}`))
	if err != nil {
		t.Fatal(err)
	}
	before := compiled(t, v2(nil, with("conditional@1", model.Allow, "wide", `{"arguments":{`+strings.Join(params, ",")+`}}`)))
	after := compiled(t, v2(nil, with("conditional@1", model.Allow, "wide", `{"arguments":{`+strings.Join(params[1:], ",")+`}}`)))
	got := Compare(before, after, []uuid.UUID{agent}, []uuid.UUID{integration}, map[string]Tool{"wide": wide})
	if len(got) != 1 || got[0].Example != nil || !got[0].Widens() {
		t.Fatalf("%+v", got)
	}
	// What is simple is still compared, whatever comes before it. The names of the
	// tools decide the order.
	all := tools(t)
	for i := range 30 {
		all[fmt.Sprintf("a.wide-%02d", i)] = wide
	}
	many := func(params []string, reads model.Decision) *Compiled {
		d := v2(nil, rule("reads", reads, "incident.get"))
		for i := range 30 {
			r := with("conditional@1", model.Allow, fmt.Sprintf("a.wide-%02d", i), `{"arguments":{`+strings.Join(params, ",")+`}}`)
			r.ID = fmt.Sprintf("wide-%02d", i)
			d.Rules = append(d.Rules, r)
		}
		return compiled(t, d)
	}
	got = Compare(many(params[:11], model.Allow), many(params[1:12], model.Deny), []uuid.UUID{agent}, []uuid.UUID{integration}, all)
	open := 0
	for _, d := range got[:len(got)-1] {
		if d.Example == nil && d.Widens() {
			open++
		}
	}
	if last := got[len(got)-1]; open == 0 || last.Example == nil || last.Widens() || last.Tool != "incident.get" {
		t.Errorf("%d tools were not compared, and the last one is %+v", open, last)
	}
	if slices.ContainsFunc(Compare(before, before, []uuid.UUID{agent}, []uuid.UUID{integration}, map[string]Tool{"wide": wide}), Change.Widens) {
		t.Error("equal rules are wider")
	}
}
