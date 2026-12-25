package rules

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"slices"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/strict"
)

// MaxValues bounds the values that one condition may list.
const MaxValues = 50

// Condition tests one value. It lists values of one type or gives a range of
// whole numbers.
type Condition struct {
	// Type is string, integer or boolean.
	Type        string
	Values      []any // string, int64 or bool
	Least, Most *int64

	listed map[any]bool
}

// Match tests one value. A value of another type is unclear.
func (c Condition) Match(v any) Answer {
	v, kind := plain(v)
	switch {
	case kind != c.Type:
		return Unclear
	case c.Values != nil:
		if c.listed[v] {
			return Yes
		}
		return No
	}
	n, _ := v.(int64)
	if (c.Least != nil && n < *c.Least) || (c.Most != nil && n > *c.Most) {
		return No
	}
	return Yes
}

// plain returns a value in the form that conditions store, and its type.
func plain(v any) (any, string) {
	switch x := v.(type) {
	case string:
		return x, "string"
	case bool:
		return x, "boolean"
	case int:
		return int64(x), "integer"
	case int32:
		return int64(x), "integer"
	case int64:
		return x, "integer"
	}
	return nil, ""
}

// Scalar reads a text, a whole number or a truth value that a request could
// have. Its type is empty for anything else.
func Scalar(raw jsontext.Value) (v any, kind string) {
	switch raw.Kind() {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			v = s
		}
	case 't', 'f':
		v = raw.Kind() == 't'
	case '0':
		// The canonical document rounds a number that is not exact in JSON.
		var n int64
		if json.Unmarshal(raw, &n) == nil {
			v = n
		}
	}
	if v == nil || model.CheckValues(map[string]any{"value": v}) != nil {
		return nil, ""
	}
	return plain(v)
}

// condition is the written form. Exactly one of its three forms is used.
type condition struct {
	Equals  jsontext.Value   `json:"equals,omitzero"`
	In      []jsontext.Value `json:"in,omitzero"`
	AtLeast jsontext.Value   `json:"at_least,omitzero"`
	AtMost  jsontext.Value   `json:"at_most,omitzero"`
}

func (c condition) build() (out Condition, ok bool) {
	ranged := c.AtLeast != nil || c.AtMost != nil
	switch {
	case c.Equals != nil && c.In == nil && !ranged:
		return list([]jsontext.Value{c.Equals})
	case c.In != nil && c.Equals == nil && !ranged:
		return list(c.In)
	case ranged && c.Equals == nil && c.In == nil:
		out.Type = "integer"
		for _, end := range []struct {
			raw jsontext.Value
			at  **int64
		}{{c.AtLeast, &out.Least}, {c.AtMost, &out.Most}} {
			if end.raw == nil {
				continue
			}
			v, _ := Scalar(end.raw)
			n, whole := v.(int64)
			if !whole {
				return out, false
			}
			*end.at = &n
		}
		return out, out.Least == nil || out.Most == nil || *out.Least <= *out.Most
	}
	return out, false
}

// list accepts different values of one type.
func list(raw []jsontext.Value) (out Condition, ok bool) {
	if len(raw) == 0 || len(raw) > MaxValues {
		return out, false
	}
	out.listed = make(map[any]bool, len(raw))
	for _, r := range raw {
		v, kind := Scalar(r)
		if kind == "" || (out.Type != "" && kind != out.Type) || out.listed[v] {
			return out, false
		}
		out.Type, out.listed[v] = kind, true
		out.Values = append(out.Values, v)
	}
	return out, true
}

// conditional applies to the requests that meet all of its conditions.
var conditional = Kind{
	Name:  "conditional@1",
	Label: "Only for requests with these values",
	Since: 2,
	Build: func(r Rule) (Clause, error) {
		var in struct {
			Resource  *condition           `json:"resource,omitzero"`
			Arguments map[string]condition `json:"arguments,omitzero"`
		}
		if len(r.Params) == 0 || strict.Decode(r.Params, &in) != nil || (in.Resource == nil && len(in.Arguments) == 0) {
			return Clause{}, &Fault{"params"}
		}
		var out Clause
		if in.Resource != nil {
			c, ok := in.Resource.build()
			if !ok || c.Type != "string" {
				return Clause{}, &Fault{"params.resource"}
			}
			out.Resource = &c
		}
		names := make([]string, 0, len(in.Arguments))
		for name := range in.Arguments {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			c, ok := in.Arguments[name].build()
			if !ok {
				return Clause{}, &Fault{"params.arguments." + name}
			}
			if out.Arguments == nil {
				out.Arguments = map[string]Condition{}
			}
			out.Arguments[name] = c
		}
		return out, nil
	},
}
