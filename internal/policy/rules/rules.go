// Package rules holds the closed set of rule kinds. Every matcher is pure: no
// clock, network, database or model.
package rules

import (
	"encoding/json/jsontext"
	"fmt"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
)

// Rule is one entry of a policy document. It names one agent or one group.
type Rule struct {
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`
	AgentID       uuid.UUID      `json:"agent_id,omitzero"`
	AgentGroup    string         `json:"agent_group,omitzero"`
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
	// Arguments is nil while they are not known, for example in discovery.
	Arguments map[string]any
	// Used holds the calls of the agent in each window. A window that is missing
	// was not counted.
	Used map[model.Window]int
}

// Answer is what a matcher says about one request.
type Answer int

const (
	// No means that the rule does not apply.
	No Answer = iota
	// Yes means that the rule applies.
	Yes
	// Unclear means that the request does not say whether the rule applies.
	Unclear
)

// Kind is one compiled rule kind.
type Kind struct {
	Name  string
	Label string
	// Since is the first version of the document that knows this kind. The kinds
	// of a released version never change, because an older binary would refuse a
	// document that it claims to read.
	Since int
	// Build checks the parameters and returns what the rule means. Its errors are
	// of the type Fault.
	Build func(Rule) (Clause, error)
}

// Fault names the member of a rule that a kind refuses.
type Fault struct{ At string }

func (f *Fault) Error() string { return "invalid value at " + f.At }

// Registry is a fixed set of kinds.
type Registry struct{ kinds map[string]Kind }

// NewRegistry rejects duplicate or incomplete kinds.
func NewRegistry(kinds ...Kind) (*Registry, error) {
	r := &Registry{kinds: make(map[string]Kind, len(kinds))}
	for _, k := range kinds {
		if k.Name == "" || k.Build == nil || k.Since < 1 {
			return nil, fmt.Errorf("incomplete rule kind %q", k.Name)
		}
		if _, exists := r.kinds[k.Name]; exists {
			return nil, fmt.Errorf("duplicate rule kind %q", k.Name)
		}
		r.kinds[k.Name] = k
	}
	return r, nil
}

// Lookup returns a kind that the given version of the document knows.
func (r *Registry) Lookup(name string, version int) (Kind, bool) {
	k, ok := r.kinds[name]
	return k, ok && k.Since <= version
}

// BuiltIn returns the kinds compiled into this binary.
func BuiltIn() *Registry {
	r, err := NewRegistry(exact, conditional, limit)
	if err != nil {
		panic(err) // A programming error, caught by any test that starts here.
	}
	return r
}
