// Package connectors registers the approved tools and the connectors that may
// contact a target.
package connectors

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strings"

	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

// Catalog is the immutable set of registered tools.
type Catalog struct {
	tools  []ports.Tool
	digest string
}

var _ ports.Catalog = (*Catalog)(nil)

// NewCatalog registers the built-in tools.
func NewCatalog() (*Catalog, error) { return newCatalog(tickets.Tools()) }

func newCatalog(tools []ports.Tool) (*Catalog, error) {
	tools = slices.Clone(tools)
	slices.SortFunc(tools, func(a, b ports.Tool) int { return strings.Compare(a.Name, b.Name) })
	type entry struct {
		Name            string         `json:"name"`
		Effect          string         `json:"effect"`
		MinimumDecision string         `json:"minimum_decision"`
		Input           jsontext.Value `json:"input_schema"`
		Output          jsontext.Value `json:"output_schema"`
	}
	var entries []entry
	for i, t := range tools {
		if t.Name == "" || t.Decode == nil || !t.MinimumDecision.Valid() || (i > 0 && tools[i-1].Name == t.Name) {
			return nil, fmt.Errorf("tool %q is incomplete or registered twice", t.Name)
		}
		entries = append(entries, entry{t.Name, string(t.Effect), string(t.MinimumDecision), t.InputSchema, t.OutputSchema})
	}
	canonical, err := strict.Canonical(entries)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(canonical)
	return &Catalog{tools: tools, digest: hex.EncodeToString(sum[:])}, nil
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

// Digest identifies the tool set and its schemas.
func (c *Catalog) Digest() string { return c.digest }
