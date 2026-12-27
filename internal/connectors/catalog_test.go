package connectors

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/connectors/github"
	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Installations store these digests, and open approvals are bound to them. A
// failure here means that an upgrade switches integrations off. A new tool adds
// a set with its own digest and leaves these lines alone.
func TestReleasedToolSets(t *testing.T) {
	c, err := NewCatalog(BuiltIn())
	if err != nil {
		t.Fatal(err)
	}
	released := map[string][]string{
		tickets.Connector.Kind: {"0a1cf42d9e3a49fa81d7382dae4a9f1b22a5248c6871562c14444e01e1c0e417"},
		github.Connector.Kind:  {"1aca308885b99ac0ba441db8523892878651f0389d742a737660d6da87ab9470"},
		DisabledKind:           {"4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"},
	}
	for kind, digests := range released {
		var got []string
		for _, s := range c.sets[kind] {
			got = append(got, s.digest)
		}
		if !slices.Equal(got, digests) {
			t.Errorf("%s has the sets %v, released were %v", kind, got, digests)
		}
	}
	if len(c.sets) != len(released) {
		t.Errorf("%d connectors, %d are pinned here", len(c.sets), len(released))
	}
}

func connector(kind string, tools []ports.Tool) spec.Connector {
	return spec.Connector{Kind: kind, Tools: tools, Build: func([]byte) (spec.Exchange, error) { return nil, nil }}
}

func synthetic(name string, since int) ports.Tool {
	return ports.Tool{Name: name, Title: "Synthetic", Description: "A synthetic tool.", Effect: model.Read, MinimumDecision: model.Allow, Since: since, ResourceField: "id",
		InputSchema:  []byte(`{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`),
		OutputSchema: []byte(`{"type":"object","properties":{"id":{"type":"string"}}}`), Decode: func([]byte) (model.Arguments, error) { return nil, nil }}
}

// Properties over random histories of a connector: an integration keeps exactly
// the tools of the set it was applied with, whatever is added later or belongs
// to another connector, and loses all of them once one of them changes.
func TestToolSetHistory(t *testing.T) {
	const kind, other = "things@1", "others@1"
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 1))
		var tools []ports.Tool
		releases := 1 + r.IntN(4)
		for v := 1; v <= releases; v++ {
			for i := range 1 + r.IntN(3) {
				tool := synthetic(fmt.Sprintf("t%d.%d.%d", r.IntN(1000), v, i), v)
				tool.MinimumDecision = model.RequireApproval // so each field can change alone
				tools = append(tools, tool)
			}
		}
		r.Shuffle(len(tools), func(i, j int) { tools[i], tools[j] = tools[j], tools[i] })
		until := func(v int) (out []ports.Tool) {
			for _, tool := range tools {
				if tool.Since <= v {
					out = append(out, tool)
				}
			}
			return out
		}
		build := func(list ...spec.Connector) *Catalog {
			c, err := NewCatalog(list)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			return c
		}
		applied := 1 + r.IntN(releases)
		in := ports.Integration{Connector: kind, CatalogDigest: build(connector(kind, until(applied))).Digest(kind)}
		want := []string{}
		for _, tool := range until(applied) {
			want = append(want, tool.Name)
		}
		slices.Sort(want)

		now := build(connector(other, []ports.Tool{synthetic("x.y", 1)}), connector(kind, tools))
		state := ports.ToolSetOlder
		if applied == releases {
			state = ports.ToolSetCurrent
		}
		if names, got := now.Applied(in); !slices.Equal(names, want) || got != state {
			t.Fatalf("seed %d: applied %v %s, want %v %s", seed, names, got, want, state)
		}

		changed := slices.Clone(tools)
		victim := r.IntN(len(changed))
		switch r.IntN(4) {
		case 0:
			changed[victim].Effect = model.Write
		case 1:
			changed[victim].MinimumDecision = model.Allow
		case 2:
			changed[victim].InputSchema = []byte(`{"type":"object","required":["id"],"properties":{"id":{"type":"string","maxLength":9}}}`)
		case 3:
			changed[victim].OutputSchema = []byte(`{"type":"object","properties":{"name":{"type":"string"}}}`)
		}
		names, got := build(connector(kind, changed)).Applied(in)
		if belongs := tools[victim].Since <= applied; belongs != (got == ports.ToolSetUnknown) || belongs != (len(names) == 0) {
			t.Fatalf("seed %d: a change of %s gives %v %s", seed, tools[victim].Name, names, got)
		}
	}
}

func TestCatalogRefusals(t *testing.T) {
	good := synthetic("a.b", 1)
	noDecoder := good
	noDecoder.Decode = nil
	optional, number, unnamed := good, good, good
	optional.InputSchema = []byte(`{"properties":{"id":{"type":"string"}}}`)
	number.InputSchema = []byte(`{"required":["id"],"properties":{"id":{"type":"integer"}}}`)
	unnamed.ResourceField = ""
	changed := func(change func(*ports.Tool)) []spec.Connector {
		tool := good
		change(&tool)
		return []spec.Connector{connector("aa@1", []ports.Tool{tool})}
	}
	input := func(properties string) []spec.Connector {
		return changed(func(t *ports.Tool) {
			t.InputSchema = []byte(`{"required":["id"],"properties":{"id":{"type":"string"},` + properties + `}}`)
		})
	}
	var many []string
	for i := range 15 {
		many = append(many, fmt.Sprintf(`"a%d":{"type":"integer"}`, i))
	}
	output := func(schema string) []spec.Connector {
		return changed(func(t *ports.Tool) { t.OutputSchema = []byte(schema) })
	}
	name := func(text string) []spec.Connector { return changed(func(t *ports.Tool) { t.Name = text }) }
	one := func(tools ...ports.Tool) []spec.Connector { return []spec.Connector{connector("aa@1", tools)} }
	unbuilt := one(good)
	unbuilt[0].Build = nil
	named := func(kind string) []spec.Connector { return []spec.Connector{connector(kind, []ports.Tool{good})} }
	if _, err := NewCatalog(input(`"b":{"type":"boolean"},"c":{"type":"integer"},"d":{"type":"string"}`)); err != nil {
		t.Errorf("every type of argument: %v", err)
	}
	for name, list := range map[string][]spec.Connector{
		"kind twice":             {connector("aa@1", []ports.Tool{good}), connector("aa@1", []ports.Tool{synthetic("a.c", 1)})},
		"the disabled kind":      named(DisabledKind),
		"no kind":                named(""),
		"no major":               named("aa"),
		"major 0":                named("aa@0"),
		"no tools":               one(),
		"no build function":      unbuilt,
		"tool twice":             one(good, good),
		"tool in two kinds":      {connector("aa@1", []ports.Tool{good}), connector("bb@1", []ports.Tool{good})},
		"no set":                 one(synthetic("a.b", 0)),
		"skipped set":            one(good, synthetic("a.c", 3)),
		"tool without decode":    one(noDecoder),
		"optional resource":      one(optional),
		"number as resource":     one(number),
		"unnamed resource":       one(unnamed),
		"kind in capitals":       named("Aa@1"),
		"kind with a space":      named("a a@1"),
		"long kind":              named(strings.Repeat("a", 42) + "@1"),
		"no name":                name(""),
		"name with a space":      name("a b"),
		"name in capitals":       name("A.b"),
		"long name":              name(strings.Repeat("a", 64)),
		"no title":               changed(func(t *ports.Tool) { t.Title = "" }),
		"no description":         changed(func(t *ports.Tool) { t.Description = "" }),
		"no effect":              changed(func(t *ports.Tool) { t.Effect = "" }),
		"unknown effect":         changed(func(t *ports.Tool) { t.Effect = "delete" }),
		"no minimum decision":    changed(func(t *ports.Tool) { t.MinimumDecision = "" }),
		"write without a review": changed(func(t *ports.Tool) { t.Effect = model.Write }),
		"list as an argument":    input(`"b":{"type":"array"}`),
		"argument of any type":   input(`"b":{}`),
		"16 arguments":           input(strings.Join(many, ",")),
		"name of a vote":         input(`"vote_reason":{"type":"string"}`),
		"name of a lapse":        input(`"cause":{"type":"string"}`),
		"no output":              output(``),
		"output list":            output(`[]`),
		"output without fields":  output(`{"type":"object"}`),
		"required but unknown":   output(`{"type":"object","required":["b"],"properties":{"a":{"type":"string"}}}`),
	} {
		if _, err := NewCatalog(list); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// loose are the arguments of a tool whose author chose freely what to return.
type loose struct{ fields, summary map[string]any }

func (l loose) Fields() map[string]any  { return l.fields }
func (l loose) Summary() map[string]any { return l.summary }

// An argument that Fields leaves out or changes could change after the approval.
// One that Summary leaves out or changes would be approved unseen, and one that
// no event can hold would leave even a denial without a record. All are refused
// before a decision.
func TestForgottenArgument(t *testing.T) {
	all := map[string]any{"id": "a", "team": "network"}
	with := func(name string, v any) map[string]any {
		out := maps.Clone(all)
		out[name] = v
		return out
	}
	type row struct {
		raw  string
		args model.Arguments
		fits bool
	}
	const network = `{"id":"a","team":"network"}`
	equal := func(team any, fits bool) row {
		raw, err := json.Marshal(with("team", team))
		if err != nil {
			t.Fatal(err)
		}
		return row{string(raw), loose{with("team", team), with("team", team)}, fits}
	}
	number := func(sent string, seen any) row {
		return row{`{"id":"a","team":` + sent + `}`, loose{with("team", seen), with("team", seen)}, false}
	}
	for name, c := range map[string]row{
		"complete":             equal("network", true),
		"longest text":         equal(strings.Repeat("a", 256), true),
		"too long a text":      equal(strings.Repeat("a", 257), false),
		"text with NUL":        equal("net\x00work", false),
		"yes or no":            equal(true, true),
		"largest number":       equal(1<<53, true),
		"smallest number":      equal(int64(-1<<53), true),
		"too large a number":   equal(1<<53+1, false),
		"too small a number":   equal(int64(-1<<53-1), false),
		"list":                 equal([]string{"network"}, false),
		"rounded":              number(`9007199254740993`, 1<<53),
		"cut fraction":         number(`4503599627370496.2`, int64(1<<52)),
		"fraction":             number(`1.5`, 1.5),
		"text for a number":    number(`7`, "7"),
		"another form of it":   {`{"id":"a","team":"\u006eetwork"}`, loose{all, all}, true},
		"cut inside a letter":  {`{"id":"a","team":"сеть"}`, loose{with("team", "с\xd0"), with("team", "с\xd0")}, false},
		"not bound":            {network, loose{map[string]any{"id": "a"}, all}, false},
		"not shown":            {network, loose{all, map[string]any{"id": "a"}}, false},
		"bound differently":    {network, loose{with("team", "net"), all}, false},
		"shown differently":    {network, loose{all, with("team", "net")}, false},
		"both differ":          {network, loose{with("team", "net"), with("team", "net")}, false},
		"shown as a fraction":  {`{"id":"a","team":7}`, loose{with("team", 7), with("team", 7.0)}, false},
		"default":              {network, loose{with("mode", "force"), with("mode", "force")}, true},
		"default is not shown": {network, loose{with("mode", "force"), all}, false},
		"unlisted name":        {`{"id":"a","team":"network","no\u0000te":"b"}`, loose{with("no\x00te", "b"), with("no\x00te", "b")}, false},
		"unlisted value":       {network, loose{with("vote_reason", "a"), with("vote_reason", "a")}, false},
		"no arguments":         {network, nil, false},
	} {
		tool := synthetic("a.b", 1)
		tool.InputSchema = []byte(`{"required":["id"],"properties":{"id":{"type":"string"},"team":{"type":"string"},"mode":{"type":"string"}}}`)
		tool.Decode = func([]byte) (model.Arguments, error) { return c.args, nil }
		catalog, err := NewCatalog([]spec.Connector{connector("aa@1", []ports.Tool{tool})})
		if err != nil {
			t.Fatal(err)
		}
		used, _ := catalog.Tool("a.b")
		func() {
			defer func() {
				if v := recover(); v != nil {
					t.Errorf("%s: %v", name, v)
				}
			}()
			if args, err := used.Decode([]byte(c.raw)); (err == nil) != c.fits || (args != nil) != c.fits {
				t.Errorf("%s: %v, error %v", name, args, err)
			}
		}()
	}
}
