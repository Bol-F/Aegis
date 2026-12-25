package policy

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy/rules"
)

// Change is one way in which two policies decide the same request differently.
type Change struct {
	// Agents are treated alike by both policies.
	Agents      []uuid.UUID
	Integration uuid.UUID
	Tool        string
	Before      Verdict
	After       Verdict
	// Example is nil if there were too many kinds of requests to compare. The
	// verdicts are then only the most that some request may get, and the change
	// counts as wider.
	Example *Example
}

// Widens reports whether some request gets more than before.
func (c Change) Widens() bool {
	return c.Example == nil || c.After.Decision.Strictness() < c.Before.Decision.Strictness()
}

// Example describes a request that is decided differently. What it leaves out
// does not matter for the difference.
type Example struct {
	Arguments map[string]any
	// Other names arguments with any value that no rule of the two names.
	Other []string
	// Absent names arguments that the request leaves out.
	Absent []string
	// Calls says how many calls the agent made in each window before.
	Calls map[model.Window]int
}

const (
	// maxKinds bounds the kinds of requests for one tool.
	maxKinds = 4096
	// maxWork bounds a whole comparison. It counts evaluated rules.
	maxWork = 2_000_000
)

// Compare finds every way in which two policies decide a request differently.
// A condition answers in a few ways only, so one value for each way is enough
// to know the answer for all requests. The same agents, integrations and tools
// must be given that both policies may name.
func Compare(before, after *Compiled, agents, integrations []uuid.UUID, tools map[string]Tool) []Change {
	var out []Change
	work := 0
	for _, integration := range integrations {
		for _, name := range slices.Sorted(maps.Keys(tools)) {
			type cell struct {
				agents        []uuid.UUID
				before, after []*ready
			}
			var cells []*cell
			same := map[string]*cell{} // Agents that the same rules name.
			for _, agent := range agents {
				in := rules.Input{AgentID: agent, IntegrationID: integration, Tool: name}
				b, a := before.applying(in), after.applying(in)
				key := positions(b) + "/" + positions(a)
				if same[key] == nil {
					same[key] = &cell{before: b, after: a}
					cells = append(cells, same[key])
				}
				same[key].agents = append(same[key].agents, agent)
			}
			for _, c := range cells {
				if meaning(c.before) == meaning(c.after) {
					continue
				}
				for _, change := range compare(c.before, c.after, tools[name], &work) {
					change.Agents, change.Integration, change.Tool = c.agents, integration, name
					out = append(out, change)
				}
			}
		}
	}
	return out
}

// meaning is equal for rules that decide alike. IDs and reasons do not matter.
func meaning(rs []*ready) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Effect+" "+r.Kind+" "+string(r.Params))
	}
	slices.Sort(out)
	return strings.Join(slices.Compact(out), "\n")
}

func positions(rs []*ready) string {
	var out []byte
	for _, r := range rs {
		out = append(strconv.AppendInt(out, int64(r.position), 10), ' ')
	}
	return string(out)
}

// anyOther stands for every text that no rule names.
type anyOther struct{}

// absent stands for an optional argument that is left out.
type absent struct{}

// dimension is one argument or one window. Its values differ in what the
// conditions answer.
type dimension struct {
	argument string
	window   model.Window
	values   []any
}

func compare(before, after []*ready, tool Tool, work *int) []Change {
	dimensions := split(slices.Concat(before, after), tool)
	kinds := 1
	for _, d := range dimensions {
		if kinds *= len(d.values); kinds > maxKinds {
			break
		}
	}
	if *work += kinds * (len(before) + len(after)); kinds > maxKinds || *work > maxWork {
		return []Change{{Before: most(before, tool.Minimum), After: most(after, tool.Minimum)}}
	}
	// table holds the pair of decisions for each kind of request.
	type pair [2]model.Decision
	at := make([]int, len(dimensions))
	input := func() rules.Input {
		in := rules.Input{Arguments: map[string]any{}, Used: map[model.Window]int{}}
		for i, d := range dimensions {
			switch v := d.values[at[i]].(type) {
			case absent:
			case anyOther:
				in.Arguments[d.argument] = "\x00" // No request and no rule has this text.
			case int: // Only a count is stored as int.
				in.Used[d.window] = v
			default:
				in.Arguments[d.argument] = v
			}
		}
		in.Resource, _ = in.Arguments[tool.Resource].(string)
		return in
	}
	set := func(kind int) {
		for i := len(dimensions) - 1; i >= 0; i-- {
			at[i], kind = kind%len(dimensions[i].values), kind/len(dimensions[i].values)
		}
	}
	table := make([]pair, kinds)
	for kind := range table {
		set(kind)
		in := input()
		table[kind] = pair{decide(before, in, tool.Minimum).Decision, decide(after, in, tool.Minimum).Decision}
	}
	var out []Change
	seen := map[pair]bool{}
	for kind, p := range table {
		if p[0] == p[1] || seen[p] {
			continue
		}
		seen[p] = true
		set(kind)
		in := input()
		example := &Example{Arguments: map[string]any{}, Calls: map[model.Window]int{}}
		// A dimension is left out if the difference holds for all of its values,
		// together with those left out before.
		free := make([]bool, len(dimensions))
		for i := range dimensions {
			free[i] = true
			if !holds(table, p, at, free, func(i int) int { return len(dimensions[i].values) }) {
				free[i] = false
			}
		}
		for i, d := range dimensions {
			if free[i] {
				continue
			}
			switch v := d.values[at[i]].(type) {
			case int:
				example.Calls[d.window] = v
			case absent:
				example.Absent = append(example.Absent, d.argument)
			case anyOther:
				example.Other = append(example.Other, d.argument)
			default:
				example.Arguments[d.argument] = v
			}
		}
		out = append(out, Change{Before: decide(before, in, tool.Minimum), After: decide(after, in, tool.Minimum), Example: example})
	}
	return out
}

// holds reports whether every kind of request has the given pair that agrees
// with at in all dimensions that are not free.
func holds[P comparable](table []P, want P, at []int, free []bool, size func(int) int) bool {
	var walk func(i, kind int) bool
	walk = func(i, kind int) bool {
		if i == len(at) {
			return table[kind] == want
		}
		if !free[i] {
			return walk(i+1, kind*size(i)+at[i])
		}
		for v := range size(i) {
			if !walk(i+1, kind*size(i)+v) {
				return false
			}
		}
		return true
	}
	return walk(0, 0)
}

// most returns the most that some request may get.
func most(applying []*ready, floor model.Decision) Verdict {
	return outlook(applying, floor).Verdict
}

// split finds one value for each way in which the conditions of these rules can
// answer.
func split(applying []*ready, tool Tool) []dimension {
	named := map[string][]rules.Condition{}
	counts := map[model.Window][]int{}
	for _, r := range applying {
		if c := r.clause.Resource; c != nil {
			named[tool.Resource] = append(named[tool.Resource], *c)
		}
		for argument, c := range r.clause.Arguments {
			named[argument] = append(named[argument], c)
		}
		if l := r.clause.Limit; l != nil {
			counts[l.Window] = append(counts[l.Window], l.Calls)
		}
	}
	var out []dimension
	for _, name := range slices.Sorted(maps.Keys(named)) {
		out = append(out, dimension{argument: name, values: values(tool.Arguments[name], named[name])})
	}
	for _, w := range slices.Sorted(maps.Keys(counts)) {
		d := dimension{window: w, values: []any{0}}
		slices.Sort(counts[w])
		for _, n := range slices.Compact(counts[w]) {
			d.values = append(d.values, n)
		}
		out = append(out, d)
	}
	return out
}

// values returns possible values of an argument that the conditions tell apart.
// They change their answer only at a value that they name or next to it.
func values(a Argument, conditions []rules.Condition) []any {
	var candidates []any
	add := func(v any) {
		if a.accepts(v) {
			candidates = append(candidates, v)
		}
	}
	near := func(n int64) {
		add(n)
		add(n - 1)
		add(n + 1)
	}
	switch {
	case a.Type == "boolean":
		add(false)
		add(true)
	case a.Enum != nil:
		candidates = a.Enum
	default:
		for _, c := range conditions {
			for _, v := range c.Values {
				if n, whole := v.(int64); whole {
					near(n)
				} else {
					add(v)
				}
			}
			for _, end := range []*int64{c.Least, c.Most} {
				if end != nil {
					near(*end)
				}
			}
		}
		if a.Type == "string" {
			candidates = append(candidates, anyOther{})
		}
	}
	if len(candidates) == 0 && a.Type == "integer" {
		// The rules name only numbers that no request has.
		var n int64
		if a.Least != nil {
			n = *a.Least
		}
		candidates = append(candidates, n)
	}
	if !a.Required {
		candidates = append(candidates, absent{})
	}
	var out []any
	seen := map[string]bool{}
	for _, v := range candidates {
		answers := make([]byte, len(conditions))
		for i, c := range conditions {
			switch v.(type) {
			case absent:
				answers[i] = byte(rules.Unclear)
			case anyOther:
				answers[i] = byte(rules.No)
			default:
				answers[i] = byte(c.Match(v))
			}
		}
		if !seen[string(answers)] {
			seen[string(answers)] = true
			out = append(out, v)
		}
	}
	return out
}
