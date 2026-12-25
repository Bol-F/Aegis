package rules

// exact applies to every request of its agent, integration and tool.
var exact = Kind{
	Name:  "exact",
	Label: "Exact agent, integration and tool",
	Since: 1,
	Build: func(r Rule) (Clause, error) {
		if len(r.Params) != 0 {
			return Clause{}, &Fault{"params"}
		}
		return Clause{}, nil
	},
}
