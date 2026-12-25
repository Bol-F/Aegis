package rules

import (
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/strict"
)

// MaxCalls bounds a limit, because the calls are counted for each request.
const MaxCalls = 1000

// limit denies once an agent used up its calls. It only denies, so it narrows
// every permission and no other rule can go around it.
var limit = Kind{
	Name:  "limit@1",
	Label: "Denied after a number of calls",
	Since: 2,
	Build: func(r Rule) (Clause, error) {
		var in struct {
			Calls int          `json:"calls"`
			Per   model.Window `json:"per"`
		}
		if len(r.Params) == 0 || strict.Decode(r.Params, &in) != nil || in.Calls < 1 || in.Calls > MaxCalls || in.Per.Length() == 0 {
			return Clause{}, &Fault{"params"}
		}
		if r.Effect != string(model.Deny) {
			return Clause{}, &Fault{"effect"}
		}
		return Clause{Limit: &Limit{Calls: in.Calls, Window: in.Per}}, nil
	},
}
