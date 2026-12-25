package policy

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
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
	// More means that other requests change between the same two decisions, and
	// that no example of this comparison stands for them.
	More bool
}

// Widens reports whether some request gets more than before.
func (c Change) Widens() bool {
	return c.Example == nil || c.After.Decision.Strictness() < c.Before.Decision.Strictness()
}

// Example describes requests that are decided differently. What it leaves out
// does not matter for the difference.
type Example struct {
	Arguments map[string]any
	// Alike says for how many further values of an argument the same holds. A
	// text is counted only if a rule or the schema of the tool names it, a number
	// always.
	Alike map[string]int
	// Other names arguments with any value that no rule of the two names.
	Other []string
	// Absent names arguments that the request leaves out. A connector may fill one
	// in. The request is then decided with that value.
	Absent []string
	// Calls says after how many calls in a window the difference begins.
	Calls map[model.Window]int
}

const (
	// maxKinds bounds the kinds of requests for one tool.
	maxKinds = 4096
	// maxWork bounds a whole comparison. It counts the conditions that are tested.
	maxWork = 5_000_000
	// maxWays bounds the examples for one pair of decisions.
	maxWays = 5
)

// operation is a tool of an integration.
type operation struct {
	integration uuid.UUID
	tool        string
}

// Compare finds every way in which two policies decide a request differently.
// A condition answers in a few ways only, so one value for each way is enough
// to know the answer for all requests. The same agents, integrations and tools
// must be given that both policies may name. The time is bounded, whatever the
// policies are. What was not compared counts as wider.
func Compare(before, after *Compiled, agents, integrations []uuid.UUID, tools map[string]Tool) []Change {
	var out []Change
	left := maxWork
	had, has := before.byOperation(), after.byOperation()
	// Rules with the same number decide alike. IDs and reasons do not matter.
	numbers, number := map[string]int{}, map[*ready]int{}
	for _, c := range []*Compiled{before, after} {
		for i := range c.rules {
			r := &c.rules[i]
			meaning := r.Effect + " " + r.Kind + " " + string(r.Params)
			if _, known := numbers[meaning]; !known {
				numbers[meaning] = len(numbers)
			}
			number[r] = numbers[meaning]
		}
	}
	alike := func(a, b []*ready) bool {
		meaning := func(rs []*ready) []int {
			var out []int
			for _, r := range rs {
				out = append(out, number[r])
			}
			slices.Sort(out)
			return slices.Compact(out)
		}
		return slices.Equal(meaning(a), meaning(b))
	}
	for _, integration := range integrations {
		for _, name := range slices.Sorted(maps.Keys(tools)) {
			at := operation{integration, name}
			if len(had[at])+len(has[at]) == 0 {
				continue
			}
			type cell struct {
				agents        []uuid.UUID
				before, after []*ready
			}
			var cells []*cell
			same := map[string]*cell{} // Agents that the same rules name.
			for _, agent := range agents {
				b, a := naming(had[at], agent), naming(has[at], agent)
				key := positions(b) + "/" + positions(a)
				if same[key] == nil {
					same[key] = &cell{before: b, after: a}
					cells = append(cells, same[key])
				}
				same[key].agents = append(same[key].agents, agent)
			}
			for _, c := range cells {
				if alike(c.before, c.after) {
					continue
				}
				for _, change := range compare(c.before, c.after, tools[name], &left) {
					change.Agents, change.Integration, change.Tool = c.agents, integration, name
					out = append(out, change)
				}
			}
		}
	}
	return out
}

func (c *Compiled) byOperation() map[operation][]*ready {
	out := map[operation][]*ready{}
	for i := range c.rules {
		r := &c.rules[i]
		at := operation{r.IntegrationID, r.Tool}
		out[at] = append(out[at], r)
	}
	return out
}

func naming(rs []*ready, agent uuid.UUID) []*ready {
	var out []*ready
	for _, r := range rs {
		if r.names(agent) {
			out = append(out, r)
		}
	}
	return out
}

func positions(rs []*ready) string {
	var out []byte
	for _, r := range rs {
		out = append(strconv.AppendInt(out, int64(r.position), 10), ' ')
	}
	return string(out)
}

// take uses up a part of the work that is left. It takes nothing if that is not
// enough, so what is simple can still be compared after something that is not.
func take(left *int, work int) bool {
	if work > *left {
		return false
	}
	*left -= work
	return true
}

// anyOther stands for every text that no rule names.
type anyOther struct{}

// absent stands for an optional argument that is left out.
type absent struct{}

// dimension is one argument or one window. Its values differ in what the
// conditions answer. A count stands for all counts up to the next one.
type dimension struct {
	argument string
	window   model.Window
	values   []any
	alike    []int // further values like each value of an argument
}

// space holds a pair of decisions for each kind of request.
type space struct {
	dimensions []dimension
	pairs      []pair
}

// pair is what both policies decide. It is empty for a kind that cannot exist.
type pair [2]model.Decision

// place turns the number of a kind into one value for each dimension.
func (s space) place(kind int) []int {
	at := make([]int, len(s.dimensions))
	for i := len(s.dimensions) - 1; i >= 0; i-- {
		n := len(s.dimensions[i].values)
		at[i], kind = kind%n, kind/n
	}
	return at
}

// request makes a request of this kind. The windows come last, the shortest
// first. A call of the last minute is also one of the last hour, so not every
// pair of counts can exist.
func (s space) request(at []int, tool Tool) (in rules.Input, possible bool) {
	in = rules.Input{Arguments: map[string]any{}, Used: map[model.Window]int{}}
	made := 0
	for i, d := range s.dimensions {
		switch v := d.values[at[i]].(type) {
		case absent:
		case anyOther:
			in.Arguments[d.argument] = "\x00" // No request and no rule has this text.
		case int: // Only a count is stored as int.
			if next := at[i] + 1; next < len(d.values) && made >= d.values[next].(int) {
				return in, false
			}
			made = max(made, v)
			in.Used[d.window] = made
		default:
			in.Arguments[d.argument] = v
		}
	}
	in.Resource, _ = in.Arguments[tool.Resource].(string)
	return in, true
}

// each visits the kinds that agree with at in all dimensions that are not free,
// until visit returns false.
func (s space) each(at []int, free []bool, visit func(kind int) bool) bool {
	var walk func(i, kind int) bool
	walk = func(i, kind int) bool {
		if i == len(at) {
			return visit(kind)
		}
		n := len(s.dimensions[i].values)
		if !free[i] {
			return walk(i+1, kind*n+at[i])
		}
		for v := range n {
			if !walk(i+1, kind*n+v) {
				return false
			}
		}
		return true
	}
	return walk(0, 0)
}

// all reports whether every such kind that can exist has the given pair.
func (s space) all(at []int, free []bool, want pair) bool {
	return s.each(at, free, func(kind int) bool { return s.pairs[kind] == want || s.pairs[kind] == pair{} })
}

func compare(before, after []*ready, tool Tool, left *int) []Change {
	rs := slices.Concat(before, after)
	dimensions, ok := split(rs, tool, left)
	kinds := 1
	for _, d := range dimensions {
		// Without any value the schema and the rules contradict each other, and
		// nobody can tell what a request gets.
		if kinds *= len(d.values); kinds == 0 || kinds > maxKinds {
			ok = false
			break
		}
	}
	if len(dimensions) > 0 {
		conditions := maxWays * len(dimensions)
		for _, r := range rs {
			conditions += 1 + len(r.clause.Arguments)
		}
		ok = ok && take(left, kinds*conditions)
	}
	if !ok {
		return []Change{{Before: most(before, tool.Minimum), After: most(after, tool.Minimum)}}
	}
	s := space{dimensions, make([]pair, kinds)}
	for kind := range s.pairs {
		if in, possible := s.request(s.place(kind), tool); possible {
			s.pairs[kind] = pair{decide(before, in, tool.Minimum).Decision, decide(after, in, tool.Minimum).Decision}
		}
	}
	var out []Change
	covered := make([]bool, kinds)
	last := map[pair]int{} // the newest change of each pair
	ways := map[pair]int{}
	for kind, p := range s.pairs {
		if p[0] == p[1] || covered[kind] {
			continue
		}
		if ways[p] == maxWays {
			out[last[p]].More = true
			continue
		}
		at := s.place(kind)
		in, _ := s.request(at, tool)
		last[p], ways[p] = len(out), ways[p]+1
		out = append(out, Change{Before: decide(before, in, tool.Minimum), After: decide(after, in, tool.Minimum), Example: s.explain(at, p, in, covered)})
	}
	return out
}

// explain describes as many kinds as possible that are decided like the one at
// this place, and marks them as covered. A dimension is left out if the
// difference holds for all of its values, together with those left out before.
func (s space) explain(at []int, p pair, in rules.Input, covered []bool) *Example {
	free := make([]bool, len(at))
	for i := range free {
		free[i] = true
		free[i] = s.all(at, free, p)
	}
	mark := func(at []int) {
		s.each(at, free, func(kind int) bool { covered[kind] = covered[kind] || s.pairs[kind] == p; return true })
	}
	mark(at)
	out := &Example{Arguments: map[string]any{}, Alike: map[string]int{}, Calls: map[model.Window]int{}}
	for i, d := range s.dimensions {
		if free[i] {
			continue
		}
		switch v := d.values[at[i]].(type) {
		case int:
			out.Calls[d.window] = in.Used[d.window]
			// The difference goes on until the next limit that ends it.
			for on := slices.Clone(at); on[i]+1 < len(d.values); {
				if on[i]++; !s.all(on, free, p) {
					break
				}
				mark(on)
			}
		case absent:
			out.Absent = append(out.Absent, d.argument)
		case anyOther:
			out.Other = append(out.Other, d.argument)
		default:
			out.Arguments[d.argument] = v
			if n := d.alike[at[i]]; n > 0 {
				out.Alike[d.argument] = n
			}
		}
	}
	return out
}

// most returns the most that some request may get.
func most(applying []*ready, floor model.Decision) Verdict {
	return outlook(applying, floor).Verdict
}

// split finds one value for each way in which the conditions of these rules can
// answer. It returns false if there is not enough work left for that.
func split(applying []*ready, tool Tool, left *int) ([]dimension, bool) {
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
		d := dimension{argument: name}
		a := tool.Arguments[name]
		candidates := candidates(a, named[name])
		if !take(left, len(candidates)*len(named[name])) {
			return nil, false
		}
		d.values, d.alike = distinct(a, candidates, named[name])
		out = append(out, d)
	}
	for _, w := range slices.SortedFunc(maps.Keys(counts), func(a, b model.Window) int { return cmp.Compare(a.Length(), b.Length()) }) {
		d := dimension{window: w, values: []any{0}}
		slices.Sort(counts[w])
		for _, n := range slices.Compact(counts[w]) {
			d.values = append(d.values, n)
		}
		out = append(out, d)
	}
	return out, true
}

// candidates returns possible values of an argument, so that each way in which
// the conditions can answer is among them. They change their answer only at a
// value that they name or next to it. The values that stand for most requests
// come first, because the first examples are shown.
func candidates(a Argument, conditions []rules.Condition) []any {
	var out []any
	if a.Type == "string" && a.Enum == nil {
		out = append(out, anyOther{})
	}
	if !a.Required {
		out = append(out, absent{})
	}
	seen := map[any]bool{}
	add := func(v any) {
		if a.accepts(v) && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	near := func(n int64) {
		add(n)
		add(n - 1)
		add(n + 1)
	}
	if a.Type == "boolean" {
		add(false)
		add(true)
	}
	for _, v := range a.Enum {
		add(v)
	}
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
	// The rules may name only numbers that no request has. With both ends,
	// distinct can count all numbers. An end that the schema names is the better
	// example.
	ends := []any{}
	for i, end := range []*int64{a.Least, a.Most} {
		if end != nil {
			add(*end)
		} else {
			ends = append(ends, []any{int64(-largest), int64(largest)}[i])
		}
	}
	for _, end := range ends {
		add(end)
	}
	return out
}

// distinct keeps the first candidate for each way in which the conditions
// answer, and says how many further values are like it.
func distinct(a Argument, candidates []any, conditions []rules.Condition) (values []any, alike []int) {
	seen := map[string]int{}
	numbers := map[int64]int{} // the place in values
	answers := make([]byte, len(conditions))
	for _, v := range candidates {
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
		at, known := seen[string(answers)]
		if !known {
			seen[string(answers)] = len(values)
			at = len(values)
			values, alike = append(values, v), append(alike, 0)
		} else {
			alike[at]++
		}
		if n, number := v.(int64); number {
			numbers[n] = at
		}
	}
	if a.Enum == nil {
		// All numbers between two candidates are like the lower one, because every
		// number that a condition names has both of its neighbors here.
		sorted := slices.Sorted(maps.Keys(numbers))
		for i := 1; i < len(sorted); i++ {
			at := numbers[sorted[i-1]]
			alike[at] = min(alike[at]+int(sorted[i]-sorted[i-1]-1), largest-1)
		}
	}
	return values, alike
}
