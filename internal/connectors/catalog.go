// Package connectors registers the approved tools and the connectors that may
// contact a target.
package connectors

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

// Family is one connector kind with the tools it offers.
type Family struct {
	Kind  string
	Tools []ports.Tool
}

// toolSet is one released state of a family. An integration revision stores
// the digest of the set that an operator applied.
type toolSet struct {
	digest string
	names  []string
}

// Catalog is the immutable set of registered tools.
type Catalog struct {
	tools []ports.Tool
	sets  map[string][]toolSet // by kind, oldest first
}

var _ ports.Catalog = (*Catalog)(nil)

// BuiltIn lists the connectors of this release.
func BuiltIn() []Family { return []Family{{DisabledKind, nil}, {tickets.Kind, tickets.Tools()}} }

// NewCatalog registers families.
func NewCatalog(families []Family) (*Catalog, error) {
	c := &Catalog{sets: map[string][]toolSet{}}
	for _, f := range families {
		if _, taken := c.sets[f.Kind]; taken || f.Kind == "" {
			return nil, fmt.Errorf("connector %q is unnamed or registered twice", f.Kind)
		}
		tools := slices.Clone(f.Tools)
		slices.SortFunc(tools, byName)
		newest := 1
		for _, t := range tools {
			if _, taken := c.Tool(t.Name); taken || t.Name == "" || t.Decode == nil || !t.MinimumDecision.Valid() || t.Since < 1 || !identifies(t) {
				return nil, fmt.Errorf("tool %q is incomplete or registered twice", t.Name)
			}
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

// identifies reports whether every accepted request names its resource.
func identifies(t ports.Tool) bool {
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	return json.Unmarshal(t.InputSchema, &schema) == nil && slices.Contains(schema.Required, t.ResourceField) && schema.Properties[t.ResourceField].Type == "string"
}

// named refuses a request whose resource is empty before anything is decided.
func named(t ports.Tool) ports.Tool {
	decode := t.Decode
	t.Decode = func(raw []byte) (model.Arguments, error) {
		args, err := decode(raw)
		if err == nil && t.Resource(args.Summary()) == "" {
			return nil, strict.Fail(strict.InvalidValue)
		}
		return args, err
	}
	return t
}

func byName(a, b ports.Tool) int { return strings.Compare(a.Name, b.Name) }

// setOf digests the tools that a family had in one set. Installations store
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

// Digest identifies the newest tool set of a connector kind. It is empty for a
// kind that is not registered.
func (c *Catalog) Digest(kind string) string { return c.newest(kind).digest }

// Offers lists the tools of a connector kind.
func (c *Catalog) Offers(kind string) []string { return slices.Clone(c.newest(kind).names) }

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
