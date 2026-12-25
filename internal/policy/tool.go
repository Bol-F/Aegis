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
// not read here refuses nothing.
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
			Type      string           `json:"type"`
			Enum      []jsontext.Value `json:"enum"`
			Minimum   *int64           `json:"minimum"`
			Maximum   *int64           `json:"maximum"`
			MinLength *int64           `json:"minLength"`
			MaxLength *int64           `json:"maxLength"`
			Pattern   string           `json:"pattern"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(inputSchema, &schema); err != nil {
		return Tool{}, fmt.Errorf("input schema: %w", err)
	}
	out := Tool{Minimum: minimum, Resource: resource, Arguments: map[string]Argument{}}
	for name, p := range schema.Properties {
		a := Argument{Type: p.Type, Required: slices.Contains(schema.Required, name), Least: p.Minimum, Most: p.Maximum, Short: p.MinLength, Long: p.MaxLength}
		for _, raw := range p.Enum {
			v, _ := rules.Scalar(raw)
			a.Enum = append(a.Enum, v)
		}
		if p.Pattern != "" {
			a.Pattern, _ = regexp.Compile(p.Pattern) // Another dialect refuses nothing here.
		}
		out.Arguments[name] = a
	}
	return out, nil
}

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
		return a.Type == "integer" && (a.Least == nil || x >= *a.Least) && (a.Most == nil || x <= *a.Most)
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
		}
	}
	if c.Resource != nil {
		test("resource", t.Resource, *c.Resource)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Arguments)) {
		test("arguments."+name, name, c.Arguments[name])
	}
}
