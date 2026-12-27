// Package policy validates policy documents and evaluates them. Deny wins over
// review, review wins over permission, and no match denies.
package policy

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy/rules"
	"github.com/Bol-F/Aegis/internal/strict"
)

// The versions of a policy document. What a version may contain never changes
// after its release, so an older binary refuses a document that it cannot
// evaluate as a whole.
const (
	Schema  = "policy/v1"
	Schema2 = "policy/v2"
)

// Bounds of a document. An older version keeps its own number of rules.
const (
	MaxRulesV1 = 100
	MaxRules   = 200
	MaxGroups  = 20
	MaxMembers = 200
	// MaxBytes bounds the canonical document, because each request loads it.
	MaxBytes = 64 << 10
	// MaxApplying bounds the rules for one agent, integration and tool, because
	// an event names every rule that applied.
	MaxApplying = 100
)

type version struct{ number, rules, groups int }

var versions = map[string]version{
	Schema:  {number: 1, rules: MaxRulesV1},
	Schema2: {number: 2, rules: MaxRules, groups: MaxGroups},
}

var (
	idPattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)
	reasonPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{2,62}$`)
	reserved      = model.ReservedReasons()
)

// Document is a policy document.
type Document struct {
	Schema string `json:"schema"`
	ID     string `json:"id"`
	// Groups names sets of agents for the rules of this document. Whoever
	// publishes it decides who belongs to them.
	Groups map[string][]uuid.UUID `json:"groups,omitzero"`
	Rules  []rules.Rule           `json:"rules"`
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
	DuplicateAgent       = "duplicate_agent"
	UnknownKind          = "unknown_kind"
	UnknownAgent         = "unknown_agent"
	UnknownGroup         = "unknown_group"
	UnknownIntegration   = "unknown_integration"
	UnknownTool          = "unknown_tool"
	UnknownArgument      = "unknown_argument"
	ImpossibleValue      = "impossible_value"
	BelowMinimumDecision = "below_minimum_decision"
	ReservedReason       = "reserved_reason"
	TooManyForOneTool    = "too_many_for_one_tool"
	TooLarge             = "too_large"
)

// OtherConnector warns that a rule has no effect, because the integration does
// not offer the tool. Such a document stays valid: an old policy must still
// compile after an integration moved to another connector.
const OtherConnector = "other_connector"

// References are the records and tools that a document may name.
type References struct {
	Agents       map[uuid.UUID]bool
	Integrations map[uuid.UUID]bool
	Tools        map[string]Tool
}

// Parse strictly decodes a document. Field-level problems are left to Check.
func Parse(data []byte) (Document, error) {
	var doc Document
	if err := strict.Decode(data, &doc); err != nil {
		return Document{}, err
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

// problems collects different problems in the order in which they are found.
type problems []Problem

func (p *problems) add(path, code string) {
	if next := (Problem{path, code}); !slices.Contains(*p, next) {
		*p = append(*p, next)
	}
}

func at(rule int, member string) string { return fmt.Sprintf("rules[%d].%s", rule, member) }

// build turns the rules into their evaluated form. It reports everything that
// is wrong without looking at a record, so Check never accepts a document that
// Compile refuses.
func (d Document) build(registry *rules.Registry) ([]ready, problems) {
	var bad problems
	v, known := versions[d.Schema]
	if !known {
		bad.add("schema", InvalidValue)
	}
	if !idPattern.MatchString(d.ID) {
		bad.add("id", InvalidValue)
	}
	// A forgotten list must not publish a policy that denies everything. An
	// empty list says so.
	if !known || d.Rules == nil || len(d.Rules) > v.rules {
		if known {
			bad.add("rules", InvalidValue)
		}
		return nil, bad
	}
	if (d.Groups != nil && v.groups == 0) || len(d.Groups) > v.groups {
		bad.add("groups", InvalidValue)
		return nil, bad
	}
	groups := map[string]map[uuid.UUID]bool{}
	for _, name := range slices.Sorted(maps.Keys(d.Groups)) {
		if !idPattern.MatchString(name) || len(d.Groups[name]) > MaxMembers {
			bad.add("groups."+name, InvalidValue)
			continue
		}
		groups[name] = make(map[uuid.UUID]bool, len(d.Groups[name]))
		for _, id := range d.Groups[name] {
			if groups[name][id] {
				bad.add("groups."+name, DuplicateAgent)
			}
			groups[name][id] = true
		}
	}
	out := make([]ready, 0, len(d.Rules))
	seen := map[string]bool{}
	for i, r := range d.Rules {
		if !idPattern.MatchString(r.ID) {
			bad.add(at(i, "id"), InvalidValue)
		} else if seen[r.ID] {
			bad.add(at(i, "id"), DuplicateRuleID)
		}
		seen[r.ID] = true
		next := ready{Rule: r, position: i, effect: model.Decision(r.Effect), agents: groups[r.AgentGroup]}
		if !next.effect.Valid() {
			bad.add(at(i, "effect"), InvalidValue)
		}
		if kind, ok := registry.Lookup(r.Kind, v.number); !ok {
			bad.add(at(i, "kind"), UnknownKind)
		} else if clause, err := kind.Build(r); err != nil {
			fault, _ := errors.AsType[*rules.Fault](err)
			if fault == nil {
				fault = &rules.Fault{At: "params"}
			}
			bad.add(at(i, fault.At), InvalidValue)
		} else {
			next.clause = clause
		}
		switch {
		case r.AgentGroup == "":
			if r.AgentID == uuid.Nil() {
				bad.add(at(i, "agent_id"), UnknownAgent)
			}
		case v.groups == 0 || r.AgentID != uuid.Nil():
			bad.add(at(i, "agent_group"), InvalidValue)
		case next.agents == nil:
			bad.add(at(i, "agent_group"), UnknownGroup)
		}
		if !reasonPattern.MatchString(r.Reason) {
			bad.add(at(i, "reason"), InvalidValue)
		}
		out = append(out, next)
	}
	return out, bad
}

// Check validates the whole document against current references.
func Check(doc Document, registry *rules.Registry, refs References) []Problem {
	built, bad := doc.build(registry)
	for _, name := range slices.Sorted(maps.Keys(doc.Groups)) {
		if slices.ContainsFunc(doc.Groups[name], func(id uuid.UUID) bool { return !refs.Agents[id] }) {
			bad.add("groups."+name, UnknownAgent)
		}
	}
	type place struct {
		agent, integration uuid.UUID
		tool               string
	}
	applying := map[place]int{}
	for i := range built {
		r := &built[i]
		if r.AgentGroup == "" && !refs.Agents[r.AgentID] {
			bad.add(at(i, "agent_id"), UnknownAgent)
		}
		if !refs.Integrations[r.IntegrationID] {
			bad.add(at(i, "integration_id"), UnknownIntegration)
		}
		if tool, known := refs.Tools[r.Tool]; !known {
			bad.add(at(i, "tool"), UnknownTool)
		} else {
			if r.effect.Valid() && r.effect.Strictness() < tool.Minimum.Strictness() {
				bad.add(at(i, "effect"), BelowMinimumDecision)
			}
			tool.check(r.clause, func(member, code string) { bad.add(at(i, "params."+member), code) })
		}
		if reserved[model.Reason(r.Reason)] {
			bad.add(at(i, "reason"), ReservedReason)
		}
		for _, agent := range r.who() {
			p := place{agent, r.IntegrationID, r.Tool}
			if applying[p]++; applying[p] > MaxApplying {
				bad.add(at(i, "tool"), TooManyForOneTool)
			}
		}
	}
	if content, _, err := Encode(doc); err != nil || len(content) > MaxBytes {
		bad.add("document", TooLarge)
	}
	return bad
}

// ready is one rule in the form that is evaluated.
type ready struct {
	rules.Rule
	position int
	effect   model.Decision
	agents   map[uuid.UUID]bool // nil if the rule names one agent
	clause   rules.Clause
}

func (r *ready) who() []uuid.UUID {
	if r.AgentGroup == "" {
		return []uuid.UUID{r.AgentID}
	}
	return slices.Collect(maps.Keys(r.agents))
}

func (r *ready) names(agent uuid.UUID) bool {
	if r.AgentGroup == "" {
		return r.AgentID == agent
	}
	return r.agents[agent]
}

// Compiled is a validated document ready for evaluation. It is immutable.
type Compiled struct{ rules []ready } // by ID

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
	built, bad := doc.build(registry)
	if len(bad) > 0 {
		return nil, fmt.Errorf("%w: %s at %s", ErrUnusable, bad[0].Code, bad[0].Path)
	}
	slices.SortFunc(built, func(a, b ready) int { return strings.Compare(a.ID, b.ID) })
	return &Compiled{built}, nil
}

// Verdict is the outcome of evaluating all rules.
type Verdict struct {
	Decision model.Decision
	Reason   model.Reason
	// Rule is the displayed rule. It is empty for a default denial.
	Rule string
	// Matched holds the ID of every rule that applied. The deciding rule comes
	// first.
	Matched []string
}

// applying returns the rules for one agent, integration and tool, by ID.
func (c *Compiled) applying(in rules.Input) []*ready {
	var out []*ready
	for i := range c.rules {
		if r := &c.rules[i]; r.IntegrationID == in.IntegrationID && r.Tool == in.Tool && r.names(in.AgentID) {
			out = append(out, r)
		}
	}
	return out
}

// Limits says whether a limit can apply to an agent, integration and tool.
func (c *Compiled) Limits(agent, integration uuid.UUID, tool string) bool {
	return slices.ContainsFunc(c.applying(rules.Input{AgentID: agent, IntegrationID: integration, Tool: tool}), func(r *ready) bool { return r.clause.Limit != nil })
}

// Count returns how many calls the agent of a request made in each window. It
// may stop at the given number.
type Count func(most map[model.Window]int) (map[model.Window]int, error)

// Decide applies deny, then review, then permission. A permission that cannot
// be evaluated grants nothing. If a stricter rule cannot be evaluated and could
// change the answer, the request is denied. The floor is checked again here
// even though publication already refuses weaker rules.
//
// The calls are counted only if a count can change the answer. A request that is
// denied anyway needs none, and no limit appears among the reasons for it.
func (c *Compiled) Decide(in rules.Input, floor model.Decision, count Count) (Verdict, error) {
	applying := c.applying(in)
	most := map[model.Window]int{}
	in.Used = map[model.Window]int{}
	for _, r := range applying {
		if l := r.clause.Limit; l != nil {
			most[l.Window], in.Used[l.Window] = max(most[l.Window], l.Calls), 0
		}
	}
	v := decide(applying, in, floor)
	if len(most) == 0 || v.Decision == model.Deny {
		return v, nil
	}
	used, err := count(most)
	if err != nil {
		return Verdict{Decision: model.Deny}, err
	}
	in.Used = used
	return decide(applying, in, floor), nil
}

func decide(applying []*ready, in rules.Input, floor model.Decision) Verdict {
	var ids []string
	yes, unclear := map[model.Decision]*ready{}, map[model.Decision]*ready{}
	for _, r := range applying {
		found := yes
		switch r.clause.Match(in) {
		case rules.No:
			continue
		case rules.Unclear:
			found = unclear
		default:
			ids = append(ids, r.ID)
		}
		if found[r.effect] == nil {
			found[r.effect] = r
		}
	}
	var open *ready // the strictest rule so far that cannot be evaluated
	for _, want := range []model.Decision{model.Deny, model.RequireApproval, model.Allow} {
		r := yes[want]
		switch {
		case r == nil:
		case want.Strictness() < floor.Strictness():
			return Verdict{Decision: model.Deny, Reason: model.ReasonBelowMinimum, Rule: r.ID, Matched: decidingFirst(r.ID, ids)}
		case open != nil:
			return Verdict{Decision: model.Deny, Reason: model.ReasonConditionUnclear, Rule: open.ID, Matched: decidingFirst(open.ID, ids)}
		default:
			return Verdict{Decision: want, Reason: model.Reason(r.Reason), Rule: r.ID, Matched: decidingFirst(r.ID, ids)}
		}
		if open == nil {
			open = unclear[want]
		}
	}
	return Verdict{Decision: model.Deny, Reason: model.ReasonNoGrant, Matched: ids}
}

func decidingFirst(id string, ids []string) []string {
	return append([]string{id}, slices.DeleteFunc(slices.Clone(ids), func(other string) bool { return other == id })...)
}

// Outlook says what an agent may expect from a tool before its request is
// known. It never decides a call.
type Outlook struct {
	// Verdict is an upper bound: no request gets more. Conditions that exclude
	// each other are not noticed, so it may be that no request gets as much.
	Verdict
	// Varies means that other requests may get less.
	Varies bool
}

// Outlook answers for a tool while the arguments and the counts are unknown.
func (c *Compiled) Outlook(agent, integration uuid.UUID, tool string, floor model.Decision) Outlook {
	return outlook(c.applying(rules.Input{AgentID: agent, IntegrationID: integration, Tool: tool}), floor)
}

func outlook(applying []*ready, floor model.Decision) Outlook {
	yes, unclear := map[model.Decision]*ready{}, map[model.Decision]*ready{}
	for _, r := range applying {
		found := yes
		if r.clause.Match(rules.Input{}) == rules.Unclear {
			found = unclear
		}
		if found[r.effect] == nil {
			found[r.effect] = r
		}
	}
	show := func(r *ready, varies bool) Outlook {
		return Outlook{Verdict{Decision: r.effect, Reason: model.Reason(r.Reason), Rule: r.ID, Matched: []string{r.ID}}, varies}
	}
	deny, review, allow := model.Deny, model.RequireApproval, model.Allow
	granted := cmp.Or(yes[allow], unclear[allow])
	switch meets := func(want model.Decision) bool { return want.Strictness() >= floor.Strictness() }; {
	case yes[deny] != nil:
		return show(yes[deny], false)
	case yes[review] != nil && meets(review):
		return show(yes[review], unclear[deny] != nil)
	case yes[review] == nil && granted != nil && meets(allow):
		return show(granted, yes[allow] == nil || unclear[deny] != nil || unclear[review] != nil)
	case yes[review] == nil && unclear[review] != nil && meets(review):
		return show(unclear[review], true)
	}
	// Whatever is left is below the floor.
	if r := cmp.Or(yes[review], unclear[review], granted); r != nil {
		return Outlook{Verdict: Verdict{Decision: deny, Reason: model.ReasonBelowMinimum, Rule: r.ID, Matched: []string{r.ID}}}
	}
	return Outlook{Verdict: Verdict{Decision: deny, Reason: model.ReasonNoGrant}}
}
