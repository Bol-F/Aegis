package rules

import "errors"

// exact compares verified IDs and the exact tool name.
var exact = Kind{
	Name:  "exact",
	Label: "Exact agent, integration and tool",
	Validate: func(r Rule) error {
		if len(r.Params) != 0 {
			return errors.New("exact takes no params")
		}
		return nil
	},
	Match: func(r Rule, in Input) bool {
		return r.AgentID == in.AgentID && r.IntegrationID == in.IntegrationID && r.Tool == in.Tool
	},
}
