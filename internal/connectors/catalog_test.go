package connectors

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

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
	output := func(schema string) []spec.Connector {
		return changed(func(t *ports.Tool) { t.OutputSchema = []byte(schema) })
	}
	name := func(text string) []spec.Connector { return changed(func(t *ports.Tool) { t.Name = text }) }
	one := func(tools ...ports.Tool) []spec.Connector { return []spec.Connector{connector("aa@1", tools)} }
	unbuilt := one(good)
	unbuilt[0].Build = nil
	named := func(kind string) []spec.Connector { return []spec.Connector{connector(kind, []ports.Tool{good})} }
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
