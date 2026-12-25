package policy

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy/rules"
)

// Tool is what a policy needs to know about a registered tool.
type Tool struct {
	Minimum model.Decision
	// Resource names the argument that identifies the object.
	Resource  string
	Arguments map[string]Argument
}

// Argument is what the input schema says about one argument. A keyword that is
// not read here, or that has a value which this release cannot use, refuses
// nothing.
type Argument struct {
	Type        string
	Required    bool
	Enum        []any
	Least, Most *int64
	Short, Long *int64 // characters
	Pattern     *regexp.Regexp
}

// DescribeTool reads the input schema of a registered tool.
func DescribeTool(minimum model.Decision, resource string, inputSchema []byte) (Tool, error) {
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type      string         `json:"type"`
			Enum      jsontext.Value `json:"enum"`
			Minimum   jsontext.Value `json:"minimum"`
			Maximum   jsontext.Value `json:"maximum"`
			MinLength jsontext.Value `json:"minLength"`
			MaxLength jsontext.Value `json:"maxLength"`
			Pattern   jsontext.Value `json:"pattern"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(inputSchema, &schema); err != nil {
		return Tool{}, fmt.Errorf("input schema: %w", err)
	}
	out := Tool{Minimum: minimum, Resource: resource, Arguments: map[string]Argument{}}
	for name, p := range schema.Properties {
		a := Argument{Type: p.Type, Required: slices.Contains(schema.Required, name), Least: whole(p.Minimum), Most: whole(p.Maximum), Short: whole(p.MinLength), Long: whole(p.MaxLength)}
		for _, raw := range read[[]jsontext.Value](p.Enum) {
			v, _ := rules.Scalar(raw)
			if n := whole(raw); n != nil {
				v = *n
			}
			a.Enum = append(a.Enum, v)
		}
		if pattern := read[string](p.Pattern); pattern != "" {
			a.Pattern, _ = regexp.Compile(pattern) // Another dialect refuses nothing here.
		}
		out.Arguments[name] = a
	}
	return out, nil
}

// read returns nothing for a keyword that is missing or has another form.
func read[T any](raw jsontext.Value) (out T) {
	if raw == nil || json.Unmarshal(raw, &out) != nil {
		return *new(T)
	}
	return out
}

// whole reads a whole number in any spelling, for example 1.0 or 1e6. A schema
// may also hold a fraction or a number that a request cannot have.
func whole(raw jsontext.Value) *int64 {
	f := read[*float64](raw)
	if f == nil || *f < -largest || *f > largest {
		return nil
	}
	n := int64(*f)
	if float64(n) != *f {
		return nil
	}
	return &n
}

// largest bounds every number of a request. model.CheckValues enforces it.
const largest = 1 << 53

// accepts reports whether a request can have this value.
func (a Argument) accepts(v any) bool {
	if a.Enum != nil && !slices.Contains(a.Enum, v) {
		return false
	}
	switch x := v.(type) {
	case string:
		n := int64(utf8.RuneCountInString(x))
		return a.Type == "string" && (a.Short == nil || n >= *a.Short) && (a.Long == nil || n <= *a.Long) && (a.Pattern == nil || a.Pattern.MatchString(x))
	case int64:
		return a.Type == "integer" && -largest <= x && x <= largest && (a.Least == nil || x >= *a.Least) && (a.Most == nil || x <= *a.Most)
	case bool:
		return a.Type == "boolean"
	}
	return false
}

// check refuses conditions that no request can meet. A deny rule with a typing
// error would otherwise do nothing and nobody would notice.
func (t Tool) check(c rules.Clause, report func(member, code string)) {
	test := func(member, argument string, condition rules.Condition) {
		a, known := t.Arguments[argument]
		switch {
		case !known:
			report(member, UnknownArgument)
		case a.Type != condition.Type:
			report(member, InvalidValue)
		case condition.Values != nil:
			if slices.ContainsFunc(condition.Values, func(v any) bool { return !a.accepts(v) }) {
				report(member, ImpossibleValue)
			}
		case (condition.Most != nil && a.Least != nil && *condition.Most < *a.Least) || (condition.Least != nil && a.Most != nil && *condition.Least > *a.Most):
			report(member, ImpossibleValue)
		case a.Enum != nil && !slices.ContainsFunc(a.Enum, func(v any) bool { return a.accepts(v) && condition.Match(v) == rules.Yes }):
			report(member, ImpossibleValue)
		}
	}
	if c.Resource != nil {
		test("resource", t.Resource, *c.Resource)
		// Both would test the same value, so one of them is empty or contradicts
		// the other.
		if _, twice := c.Arguments[t.Resource]; twice {
			report("arguments."+t.Resource, InvalidValue)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Arguments)) {
		test("arguments."+name, name, c.Arguments[name])
	}
}
