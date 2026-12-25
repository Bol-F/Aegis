package rules

import "github.com/Bol-F/Aegis/internal/model"

// Clause is what a rule asks for besides its agent, integration and tool. Every
// kind has this one form. Two policies can then be compared for all requests,
// because a condition answers in a few ways only.
type Clause struct {
	Resource  *Condition
	Arguments map[string]Condition
	Limit     *Limit
}

// Limit applies once an agent made this many calls in the window that just
// ended.
type Limit struct {
	Calls  int
	Window model.Window
}

// Match applies all conditions. One that fails decides. Otherwise one that
// cannot be evaluated leaves the answer unclear.
func (c Clause) Match(in Input) Answer {
	out := Yes
	see := func(a Answer) {
		if a == No || out == No {
			out = No
		} else if a == Unclear {
			out = Unclear
		}
	}
	if c.Resource != nil {
		if in.Arguments == nil {
			see(Unclear)
		} else {
			see(c.Resource.Match(in.Resource))
		}
	}
	for name, condition := range c.Arguments {
		if v, given := in.Arguments[name]; given {
			see(condition.Match(v))
		} else {
			see(Unclear)
		}
	}
	if c.Limit != nil {
		if used, counted := in.Used[c.Limit.Window]; !counted {
			see(Unclear)
		} else if used < c.Limit.Calls {
			see(No)
		}
	}
	return out
}
