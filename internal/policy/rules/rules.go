// Package rules holds the closed set of rule kinds. Every matcher is pure: no
// clock, network, database or model.
package rules

import (
	"encoding/json/jsontext"
	"fmt"
	"uuid"
)

// Rule is one entry of a policy document.
type Rule struct {
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`
	AgentID       uuid.UUID      `json:"agent_id"`
	IntegrationID uuid.UUID      `json:"integration_id"`
	Tool          string         `json:"tool"`
	Effect        string         `json:"effect"`
	Reason        string         `json:"reason"`
	Params        jsontext.Value `json:"params,omitzero"`
}

// Input is the immutable request view that a matcher may use.
type Input struct {
	AgentID       uuid.UUID
	IntegrationID uuid.UUID
	Tool          string
	Resource      string
}

// Kind is one compiled rule kind.
type Kind struct {
	Name     string
	Label    string
	Validate func(Rule) error
	Match    func(Rule, Input) bool
}

// Registry is a fixed set of kinds.
type Registry struct{ kinds map[string]Kind }

// NewRegistry rejects duplicate or incomplete kinds.
func NewRegistry(kinds ...Kind) (*Registry, error) {
	r := &Registry{kinds: make(map[string]Kind, len(kinds))}
	for _, k := range kinds {
		if k.Name == "" || k.Validate == nil || k.Match == nil {
			return nil, fmt.Errorf("incomplete rule kind %q", k.Name)
		}
		if _, exists := r.kinds[k.Name]; exists {
			return nil, fmt.Errorf("duplicate rule kind %q", k.Name)
		}
		r.kinds[k.Name] = k
	}
	return r, nil
}

// Lookup returns a registered kind.
func (r *Registry) Lookup(name string) (Kind, bool) {
	k, ok := r.kinds[name]
	return k, ok
}

// BuiltIn returns the kinds compiled into this binary.
func BuiltIn() *Registry {
	r, err := NewRegistry(exact)
	if err != nil {
		panic(err) // A programming error, caught by any test that starts here.
	}
	return r
}
