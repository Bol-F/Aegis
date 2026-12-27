// Package connectors registers the approved tools and the connectors that may
// contact a target.
package connectors

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

// toolSet is one released state of a connector. An integration revision stores
// the digest of the set that an operator applied.
type toolSet struct {
	digest string
	names  []string
}

// Catalog is the immutable set of registered tools.
type Catalog struct {
	tools  []ports.Tool
	sets   map[string][]toolSet // by kind, oldest first
	builds map[string]func([]byte) (spec.Exchange, error)
	// replies are the limits of an answer by kind. Zero means the usual one.
	replies map[string]int
	pages   map[string]func(string) string
	output  map[string]fields // by tool
}

var _ ports.Catalog = (*Catalog)(nil)

var (
	kindPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}@[1-9][0-9]{0,2}$`)
	// toolPattern is what the filter of the events accepts.
	toolPattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,62}$`)
)

// NewCatalog registers the connector that refuses everything and the given
// ones.
func NewCatalog(list []spec.Connector) (*Catalog, error) {
	c := &Catalog{sets: map[string][]toolSet{}, builds: map[string]func([]byte) (spec.Exchange, error){}, replies: map[string]int{}, pages: map[string]func(string) string{}, output: map[string]fields{}}
	for _, f := range append([]spec.Connector{{Kind: DisabledKind}}, list...) {
		if _, taken := c.sets[f.Kind]; taken || !kindPattern.MatchString(f.Kind) {
			return nil, fmt.Errorf("connector %q has no valid kind or is registered twice", f.Kind)
		}
		if (f.Build == nil || len(f.Tools) == 0) && f.Kind != DisabledKind {
			return nil, fmt.Errorf("connector %s has no tools or cannot be built", f.Kind)
		}
		if f.ReplyLimit < 0 || f.ReplyLimit > spec.MaxReply {
			return nil, fmt.Errorf("connector %s asks for too large answers", f.Kind)
		}
		c.builds[f.Kind], c.replies[f.Kind], c.pages[f.Kind] = f.Build, f.ReplyLimit, f.Page
		tools := slices.Clone(f.Tools)
		slices.SortFunc(tools, byName)
		newest := 1
		for _, t := range tools {
			output, described := outputOf(t)
			if _, taken := c.Tool(t.Name); taken || !described || !complete(t) || !identifies(t) {
				return nil, fmt.Errorf("tool %q is incomplete or registered twice", t.Name)
			}
			c.output[t.Name] = output
			newest = max(newest, t.Since)
			c.tools = append(c.tools, named(t))
		}
		for v := 1; v <= newest; v++ {
			set, err := setOf(tools, v)
			if err != nil {
				return nil, err
			}
			if sets := c.sets[f.Kind]; len(sets) > 0 && sets[len(sets)-1].digest == set.digest {
				return nil, fmt.Errorf("connector %s has no tool that starts with set %d", f.Kind, v)
			}
			c.sets[f.Kind] = append(c.sets[f.Kind], set)
		}
	}
	slices.SortFunc(c.tools, byName)
	return c, nil
}

// complete reports whether a call of the tool can be decided and stored. The
// ledger takes only reads and writes, and a write never starts without a
// review.
func complete(t ports.Tool) bool {
	effect := t.Effect == model.Read || (t.Effect == model.Write && t.MinimumDecision != model.Allow)
	return effect && t.MinimumDecision.Valid() && toolPattern.MatchString(t.Name) && t.Title != "" && t.Description != "" && t.Decode != nil && t.Since > 0
}

// fields are the names in the output schema of a tool.
type fields struct{ known, required []string }

func outputOf(t ports.Tool) (fields, bool) {
	var schema struct {
		Required   []string                  `json:"required"`
		Properties map[string]jsontext.Value `json:"properties"`
	}
	if json.Unmarshal(t.OutputSchema, &schema) != nil || len(schema.Properties) == 0 {
		return fields{}, false
	}
	out := fields{slices.Collect(maps.Keys(schema.Properties)), schema.Required}
	return out, !slices.ContainsFunc(out.required, func(name string) bool { return !slices.Contains(out.known, name) })
}

// maxResult bounds what an agent gets of an answer.
const maxResult = 32 << 10

// copy returns a result as the JSON that the agent gets, so nothing can change
// it any more. It returns nothing if a required field is missing, if a field is
// unknown and so could be any text of the target, if a value has no JSON or if
// all of it is too large. It does not judge the values.
func (f fields) copy(result map[string]any) map[string]any {
	if result == nil {
		return nil
	}
	data, err := json.Marshal(result, json.Deterministic(true))
	if err != nil || len(data) > maxResult {
		return nil
	}
	var values map[string]jsontext.Value // Not any, which rounds a large number.
	if json.Unmarshal(data, &values) != nil {
		return nil
	}
	out := map[string]any{}
	for name, value := range values {
		if !slices.Contains(f.known, name) {
			return nil
		}
		out[name] = value
	}
	if slices.ContainsFunc(f.required, func(name string) bool { _, ok := out[name]; return !ok }) {
		return nil
	}
	return out
}

// identifies reports whether every accepted request names its resource, and
// whether a decision can be bound to each argument.
func identifies(t ports.Tool) bool {
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	if json.Unmarshal(t.InputSchema, &schema) != nil || !slices.Contains(schema.Required, t.ResourceField) || schema.Properties[t.ResourceField].Type != "string" {
		return false
	}
	for name, p := range schema.Properties {
		if slices.Contains(reserved, name) || (p.Type != "string" && p.Type != "integer" && p.Type != "boolean") {
			return false
		}
	}
	return len(schema.Properties) <= model.MaxArguments
}

// reserved are the names that a review would write over in its events.
var reserved = []string{model.SummaryCause, model.SummaryVoteReason}

// named refuses a request before anything is decided if its resource is empty
// or if a decision would not cover all of it.
func named(t ports.Tool) ports.Tool {
	var schema struct {
		Properties map[string]jsontext.Value `json:"properties"`
	}
	listed := json.Unmarshal(t.InputSchema, &schema) == nil
	decode := t.Decode
	t.Decode = func(raw []byte) (model.Arguments, error) {
		args, err := decode(raw)
		if err != nil {
			return nil, err
		}
		if !listed || args == nil || t.Resource(args.Summary()) == "" || !covered(raw, schema.Properties, args) {
			return nil, strict.Fail(strict.InvalidValue)
		}
		return args, nil
	}
	return t
}

// covered reports whether an approval would bind the request as it is and a
// reviewer would see it as it is, and whether an event can hold it. The
// connector may add a value of the input schema, for example a default.
func covered(raw []byte, listed map[string]jsontext.Value, args model.Arguments) bool {
	var given map[string]jsontext.Value
	if json.Unmarshal(raw, &given) != nil {
		return false
	}
	whole := map[string]any{}
	maps.Copy(whole, args.Fields())
	for name, value := range given {
		// The canonical form rounds, so a number must be exact before.
		var n int64
		if value.Kind() == '0' && (json.Unmarshal(value, &n) != nil || model.CheckValues(map[string]any{name: n}) != nil) {
			return false
		}
		whole[name] = value
	}
	for name := range whole {
		if _, ok := listed[name]; !ok {
			return false
		}
	}
	want, err := strict.Canonical(whole)
	for _, values := range []map[string]any{args.Fields(), args.Summary()} {
		if got, failed := strict.Canonical(values); err != nil || failed != nil || model.CheckValues(values) != nil || !bytes.Equal(got, want) {
			return false
		}
	}
	return true
}

func byName(a, b ports.Tool) int { return strings.Compare(a.Name, b.Name) }

// setOf digests the tools that a connector had in one set. Installations store
// these digests and approvals are bound to them, so the encoding never changes.
func setOf(tools []ports.Tool, version int) (toolSet, error) {
	type entry struct {
		Name            string         `json:"name"`
		Effect          string         `json:"effect"`
		MinimumDecision string         `json:"minimum_decision"`
		Input           jsontext.Value `json:"input_schema"`
		Output          jsontext.Value `json:"output_schema"`
	}
	entries, out := []entry{}, toolSet{}
	for _, t := range tools {
		if t.Since <= version {
			entries = append(entries, entry{t.Name, string(t.Effect), string(t.MinimumDecision), t.InputSchema, t.OutputSchema})
			out.names = append(out.names, t.Name)
		}
	}
	canonical, err := strict.Canonical(entries)
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(canonical)
	out.digest = hex.EncodeToString(sum[:])
	return out, nil
}

// Tool finds a tool by its exact name.
func (c *Catalog) Tool(name string) (ports.Tool, bool) {
	for _, t := range c.tools {
		if t.Name == name {
			return t, true
		}
	}
	return ports.Tool{}, false
}

// Tools lists all tools by name.
func (c *Catalog) Tools() []ports.Tool { return slices.Clone(c.tools) }

// Knows reports whether an integration may name this kind.
func (c *Catalog) Knows(kind string) bool { return len(c.sets[kind]) > 0 }

// Digest identifies the newest tool set of a connector kind. It is empty for a
// kind that is not registered.
func (c *Catalog) Digest(kind string) string { return c.newest(kind).digest }

// Offers lists the tools of a connector kind.
func (c *Catalog) Offers(kind string) []string { return slices.Clone(c.newest(kind).names) }

// Page returns the escaped path of the page that shows an object to a person.
func (c *Catalog) Page(kind, resource string) string {
	page := c.pages[kind]
	if page == nil {
		return url.PathEscape(resource)
	}
	parts := strings.Split(page(resource), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func (c *Catalog) newest(kind string) toolSet {
	if sets := c.sets[kind]; len(sets) > 0 {
		return sets[len(sets)-1]
	}
	return toolSet{}
}

// Applied returns the tools that an operator accepted with this revision, and
// how that set compares with the newest one. A set with a changed or removed
// tool is unknown and accepts nothing.
func (c *Catalog) Applied(in ports.Integration) ([]string, ports.ToolSet) {
	sets := c.sets[in.Connector]
	if len(sets) > 0 && len(c.newest(in.Connector).names) == 0 {
		return nil, ports.ToolSetNone
	}
	for i, s := range sets {
		if s.digest == in.CatalogDigest {
			if i == len(sets)-1 {
				return s.names, ports.ToolSetCurrent
			}
			return s.names, ports.ToolSetOlder
		}
	}
	return nil, ports.ToolSetUnknown
}
