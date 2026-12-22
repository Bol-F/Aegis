// Package policy validates policy documents and evaluates them. Deny wins over
// review, review wins over permission, and no match denies.
package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy/rules"
	"github.com/Bol-F/Aegis/internal/strict"
)

// Schema is the only supported document version.
const Schema = "policy/v1"

// MaxRules bounds a document.
const MaxRules = 100

var (
	idPattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)
	reasonPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{2,62}$`)
	reserved      = model.ReservedReasons()
)

// Document is a policy/v1 document.
type Document struct {
	Schema string       `json:"schema"`
	ID     string       `json:"id"`
	Rules  []rules.Rule `json:"rules"`
}

// Problem is one validation failure with a fixed code.
type Problem struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

// Problem codes.
const (
	InvalidValue         = "invalid_value"
	DuplicateRuleID      = "duplicate_rule_id"
	UnknownKind          = "unknown_kind"
	UnknownAgent         = "unknown_agent"
	UnknownIntegration   = "unknown_integration"
	UnknownTool          = "unknown_tool"
	BelowMinimumDecision = "below_minimum_decision"
	ReservedReason       = "reserved_reason"
)

// References are the records and tool floors that a document may name.
type References struct {
	Agents       map[uuid.UUID]bool
	Integrations map[uuid.UUID]bool
	// Floors maps each registered tool to its minimum decision.
	Floors map[string]model.Decision
}

// Parse strictly decodes a document. Field-level problems are left to Check.
func Parse(data []byte) (Document, error) {
	var doc Document
	if err := strict.Decode(data, &doc); err != nil {
		return Document{}, err
	}
	// A forgotten list must not publish a policy that denies everything.
	if doc.Rules == nil {
		return Document{}, strict.Fail(strict.InvalidValue)
	}
	return doc, nil
}

// Encode returns the canonical bytes and digest of a document.
func Encode(doc Document) (content []byte, digest string, err error) {
	if doc.Rules == nil {
		doc.Rules = []rules.Rule{}
	}
	content, err = strict.Canonical(doc)
	if err != nil {
		return nil, "", err
	}
	return content, Digest(content), nil
}

// Digest identifies canonical document bytes.
func Digest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Check validates the whole document against current references.
func Check(doc Document, registry *rules.Registry, refs References) []Problem {
	var out []Problem
	add := func(path, code string) { out = append(out, Problem{Path: path, Code: code}) }
	if doc.Schema != Schema {
		add("schema", InvalidValue)
	}
	if !idPattern.MatchString(doc.ID) {
		add("id", InvalidValue)
	}
	if len(doc.Rules) > MaxRules {
		add("rules", InvalidValue)
		return out
	}
	seen := map[string]bool{}
	for i, r := range doc.Rules {
		at := func(field string) string { return fmt.Sprintf("rules[%d].%s", i, field) }
		if !idPattern.MatchString(r.ID) {
			add(at("id"), InvalidValue)
		} else if seen[r.ID] {
			add(at("id"), DuplicateRuleID)
		}
		seen[r.ID] = true
		if kind, ok := registry.Lookup(r.Kind); !ok {
			add(at("kind"), UnknownKind)
		} else if err := kind.Validate(r); err != nil {
			add(at("params"), InvalidValue)
		}
		if !refs.Agents[r.AgentID] {
			add(at("agent_id"), UnknownAgent)
		}
		if !refs.Integrations[r.IntegrationID] {
			add(at("integration_id"), UnknownIntegration)
		}
		floor, known := refs.Floors[r.Tool]
		if !known {
			add(at("tool"), UnknownTool)
		}
		effect := model.Decision(r.Effect)
		if !effect.Valid() {
			add(at("effect"), InvalidValue)
		} else if known && effect.Strictness() < floor.Strictness() {
			add(at("effect"), BelowMinimumDecision)
		}
		if !reasonPattern.MatchString(r.Reason) {
			add(at("reason"), InvalidValue)
		} else if reserved[model.Reason(r.Reason)] {
			add(at("reason"), ReservedReason)
		}
	}
	return out
}

// Compiled is a validated document ready for evaluation. It is immutable.
type Compiled struct {
	doc      Document
	registry *rules.Registry
}

// ErrUnusable means that an active document cannot be evaluated. Callers must
// treat it as an unavailable policy and never as a permission.
var ErrUnusable = errors.New("policy document is unusable")

// Compile loads stored canonical bytes. It rejects a digest mismatch and every
// rule that this binary cannot evaluate. Rules are never skipped.
func Compile(content []byte, digest string, registry *rules.Registry) (*Compiled, error) {
	if Digest(content) != digest {
		return nil, fmt.Errorf("%w: digest mismatch", ErrUnusable)
	}
	doc, err := Parse(content)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnusable, err)
	}
	if doc.Schema != Schema || len(doc.Rules) > MaxRules {
		return nil, fmt.Errorf("%w: unsupported document", ErrUnusable)
	}
	ids := map[string]bool{}
	for _, r := range doc.Rules {
		kind, ok := registry.Lookup(r.Kind)
		if !ok || kind.Validate(r) != nil || !model.Decision(r.Effect).Valid() || r.ID == "" || ids[r.ID] {
			return nil, fmt.Errorf("%w: unsupported rule", ErrUnusable)
		}
		ids[r.ID] = true
	}
	return &Compiled{doc: doc, registry: registry}, nil
}

// Document returns a copy of the compiled document.
func (c *Compiled) Document() Document {
	doc := c.doc
	doc.Rules = slices.Clone(c.doc.Rules)
	return doc
}

// Verdict is the outcome of evaluating all rules.
type Verdict struct {
	Decision model.Decision
	Reason   model.Reason
	// Rule is the displayed rule. It is empty for a default denial.
	Rule string
	// Matched holds every matching rule ID. The deciding rule comes first.
	Matched []string
}

// Evaluate applies deny, then review, then permission. The floor is checked
// again here even though publication already refuses weaker rules.
func (c *Compiled) Evaluate(in rules.Input, floor model.Decision) Verdict {
	var matched []rules.Rule
	for _, r := range c.doc.Rules {
		kind, ok := c.registry.Lookup(r.Kind)
		if ok && kind.Match(r, in) {
			matched = append(matched, r)
		}
	}
	slices.SortFunc(matched, func(a, b rules.Rule) int { return strings.Compare(a.ID, b.ID) })
	ids := make([]string, 0, len(matched))
	for _, r := range matched {
		ids = append(ids, r.ID)
	}
	for _, want := range []model.Decision{model.Deny, model.RequireApproval, model.Allow} {
		for _, r := range matched {
			if model.Decision(r.Effect) != want {
				continue
			}
			if want.Strictness() < floor.Strictness() {
				return Verdict{Decision: model.Deny, Reason: model.ReasonBelowMinimum, Rule: r.ID, Matched: decidingFirst(r.ID, ids)}
			}
			return Verdict{Decision: want, Reason: model.Reason(r.Reason), Rule: r.ID, Matched: decidingFirst(r.ID, ids)}
		}
	}
	return Verdict{Decision: model.Deny, Reason: model.ReasonNoGrant, Matched: ids}
}

func decidingFirst(id string, ids []string) []string {
	at := slices.Index(ids, id)
	return append([]string{id}, slices.Delete(slices.Clone(ids), at, at+1)...)
}
