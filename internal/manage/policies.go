package manage

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"uuid"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy"
	"github.com/Bol-F/Aegis/internal/policy/rules"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/wire"
)

type policySummary struct {
	Revision    string `json:"revision"`
	Digest      string `json:"digest"`
	Publisher   string `json:"publisher"`
	PublishedAt string `json:"published_at"`
	RuleCount   int    `json:"rule_count"`
	Active      bool   `json:"active"`
}

type policyBody struct {
	policySummary
	ETag     string         `json:"etag"`
	Document jsontext.Value `json:"document"`
	Labels   labelsBody     `json:"labels"`
}

type labelsBody struct {
	Agents       map[string]string `json:"agents"`
	Integrations map[string]string `json:"integrations"`
}

func summarize(p ports.PolicyRecord, active int) policySummary {
	return policySummary{Revision: model.RevisionLabel(p.Revision), Digest: p.Digest, Publisher: p.Publisher,
		PublishedAt: stamp(p.PublishedAt), RuleCount: p.RuleCount, Active: p.Revision == active}
}

func (s *Server) policies(w http.ResponseWriter, r *http.Request, _ identity.Principal) {
	active, found, err := s.store.Policies(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items := []policySummary{}
	for _, p := range found {
		items = append(items, summarize(p, active))
	}
	wire.JSON(w, http.StatusOK, map[string]any{"active_revision": model.RevisionLabel(active), "items": items})
}

var revisionLabel = regexp.MustCompile(`^p([1-9][0-9]{0,8})$`)

func (s *Server) policy(w http.ResponseWriter, r *http.Request, _ identity.Principal) {
	number := 0 // The active revision.
	if label := r.PathValue("revision"); label != "" {
		m := revisionLabel.FindStringSubmatch(label)
		if m == nil {
			wire.Fail(w, http.StatusNotFound, model.ReasonNotFound)
			return
		}
		number, _ = strconv.Atoi(m[1])
	}
	s.answerPolicy(w, r, http.StatusOK, number)
}

func (s *Server) answerPolicy(w http.ResponseWriter, r *http.Request, status, number int) {
	active, err := s.store.PolicyByRevision(r.Context(), 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	record := active
	if number != 0 && number != active.Revision {
		if record, err = s.store.PolicyByRevision(r.Context(), number); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	labels, _, _, err := s.labels(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := policyBody{policySummary: summarize(record, active.Revision), ETag: model.RevisionLabel(record.Revision),
		Document: jsontext.Value(record.Content), Labels: labels}
	wire.JSON(w, status, out)
}

func (s *Server) labels(ctx context.Context) (labelsBody, []ports.AgentRecord, []ports.IntegrationRecord, error) {
	out := labelsBody{Agents: map[string]string{}, Integrations: map[string]string{}}
	agents, err := s.store.Agents(ctx, nil)
	if err != nil {
		return out, nil, nil, err
	}
	integrations, err := s.store.Integrations(ctx)
	if err != nil {
		return out, nil, nil, err
	}
	for _, a := range agents {
		out.Agents[a.ID.String()] = a.Slug
	}
	for _, i := range integrations {
		out.Integrations[i.ID.String()] = i.Slug
	}
	return out, agents, integrations, nil
}

// document reads a candidate. Structural errors are answered here, rule
// problems are left to policy.Check.
func document(w http.ResponseWriter, r *http.Request) (policy.Document, bool) {
	var in struct {
		Document jsontext.Value `json:"document"`
	}
	if !readUpTo(policyLimit, w, r, &in) {
		return policy.Document{}, false
	}
	doc, err := policy.Parse(in.Document)
	if err != nil {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return doc, false
	}
	return doc, true
}

// PolicyTools describes the registered tools for the checks of a policy.
func PolicyTools(catalog ports.Catalog) (map[string]policy.Tool, error) {
	out := map[string]policy.Tool{}
	for _, t := range catalog.Tools() {
		tool, err := policy.DescribeTool(t.MinimumDecision, t.ResourceField, t.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", t.Name, err)
		}
		out[t.Name] = tool
	}
	return out, nil
}

func set(ids []uuid.UUID) map[uuid.UUID]bool {
	out := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// candidateBody says whether a candidate is valid and what it was compared with.
type candidateBody struct {
	Valid    bool             `json:"valid"`
	Problems []policy.Problem `json:"problems"`
	// Warnings name rules of a valid document that no request can meet.
	Warnings []policy.Problem `json:"warnings"`
	// Digest identifies a valid document, whatever its spelling.
	Digest *string `json:"digest"`
	// The baseline is part of the answer. Publishing with its tag then fails if
	// another policy became active after this comparison.
	ComparedWith baselineBody `json:"compared_with"`
}

type baselineBody struct {
	Revision string `json:"revision"`
	ETag     string `json:"etag"`
}

// candidate is a document compared with the active policy.
type candidate struct {
	body         candidateBody
	active, next *policy.Compiled
	names        map[uuid.UUID]string
	integrations map[uuid.UUID]ports.Integration
	changes      []policy.Change
}

// compare reads a candidate and compares it. It reads configuration and changes
// nothing. It answers failures itself.
func (s *Server) compare(w http.ResponseWriter, r *http.Request) (out candidate, ok bool) {
	doc, ok := document(w, r)
	if !ok {
		return out, false
	}
	_, agents, integrations, err := s.labels(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return out, false
	}
	active, err := s.inventoryView(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return out, false
	}
	refs := policy.References{Agents: map[uuid.UUID]bool{}, Integrations: map[uuid.UUID]bool{}, Tools: s.tools}
	var who, where []uuid.UUID
	out.active, out.names, out.integrations = active.policy, map[uuid.UUID]string{}, map[uuid.UUID]ports.Integration{}
	for _, a := range agents {
		refs.Agents[a.ID], out.names[a.ID] = true, a.Slug
		who = append(who, a.ID)
	}
	for _, i := range integrations {
		refs.Integrations[i.ID], out.names[i.ID], out.integrations[i.ID] = true, i.Slug, i.Integration
		where = append(where, i.ID)
	}
	label := model.RevisionLabel(active.revision)
	out.body = candidateBody{Problems: policy.Check(doc, s.registry, refs), Warnings: []policy.Problem{}, ComparedWith: baselineBody{label, label}}
	if len(out.body.Problems) > 0 {
		return out, true
	}
	content, digest, err := policy.Encode(doc)
	if err == nil {
		out.next, err = policy.Compile(content, digest, s.registry)
	}
	if err != nil {
		s.fail(w, r, err)
		return out, false
	}
	out.body.Valid, out.body.Problems, out.body.Digest = true, []policy.Problem{}, &digest
	for i, rule := range doc.Rules {
		if s.foreign(out.integrations[rule.IntegrationID].Connector, rule.Tool) {
			out.body.Warnings = append(out.body.Warnings, policy.Problem{Path: fmt.Sprintf("rules[%d].tool", i), Code: policy.OtherConnector})
		}
	}
	out.changes = policy.Compare(out.active, out.next, who, where, s.tools)
	return out, true
}

// foreign reports whether a tool belongs to another connector. Nobody can tell
// for a connector that offers nothing.
func (s *Server) foreign(connector, tool string) bool {
	offers := s.catalog.Offers(connector)
	return len(offers) > 0 && !slices.Contains(offers, tool)
}

type changeBody struct {
	Agent       string       `json:"agent"`
	Integration string       `json:"integration"`
	Tool        string       `json:"tool"`
	Before      verdictBody  `json:"before"`
	After       verdictBody  `json:"after"`
	Widens      bool         `json:"widens"`
	Example     *exampleBody `json:"example"`
	More        bool         `json:"more"`
}

// exampleBody describes requests that are decided differently. What it leaves out
// does not matter.
type exampleBody struct {
	Arguments map[string]any       `json:"arguments"`
	Alike     map[string]int       `json:"alike"`
	Other     []string             `json:"other"`
	Absent    []string             `json:"absent"`
	Calls     map[model.Window]int `json:"calls"`
}

// preview compares the decisions for every possible request.
func (s *Server) preview(w http.ResponseWriter, r *http.Request, _ identity.Principal) {
	found, ok := s.compare(w, r)
	if !ok {
		return
	}
	changes := []changeBody{}
	for _, c := range found.changes {
		var example *exampleBody
		if e := c.Example; e != nil {
			example = &exampleBody{e.Arguments, e.Alike, orNone(e.Other), orNone(e.Absent), e.Calls}
		}
		for _, agent := range c.Agents {
			changes = append(changes, changeBody{Agent: found.names[agent], Integration: found.names[c.Integration], Tool: c.Tool,
				Before: verdict(c.Before), After: verdict(c.After), Widens: c.Widens(), Example: example, More: c.More})
		}
	}
	slices.SortStableFunc(changes, func(a, b changeBody) int {
		return cmp.Or(widerFirst(a.Widens, b.Widens), cmp.Compare(a.After.Decision.Strictness(), b.After.Decision.Strictness()))
	})
	wire.JSON(w, http.StatusOK, struct {
		candidateBody
		Changes []changeBody `json:"changes"`
	}{found.body, changes})
}

func widerFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

func orNone(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}

// Bounds of a dry run.
const (
	dryRunEach   = 200 // calls of one agent, integration and tool
	dryRunTotal  = 10_000
	dryRunListed = 100
	// dryRunWithin bounds the calls of one agent among which they are looked for,
	// and dryRunRead those of all agents.
	dryRunWithin = 20_000
	dryRunRead   = 200_000
)

// dryRunAccess says which calls were decided again.
type dryRunAccess struct {
	Agent       string `json:"agent"`
	Integration string `json:"integration"`
	Tool        string `json:"tool"`
	Calls       int    `json:"calls"`
	// Since is the time of the oldest of them.
	Since *string `json:"since"`
	// Older means that older calls may exist, which were not decided again.
	Older bool `json:"older"`
}

type dryRunCall struct {
	CallID      uuid.UUID   `json:"call_id"`
	At          string      `json:"at"`
	Agent       string      `json:"agent"`
	Integration string      `json:"integration"`
	Tool        string      `json:"tool"`
	Resource    string      `json:"resource"`
	State       string      `json:"state"`
	Reason      string      `json:"reason"`
	ApprovalID  *uuid.UUID  `json:"approval_id"`
	Before      verdictBody `json:"before"`
	After       verdictBody `json:"after"`
	Widens      bool        `json:"widens"`
}

// dryRun decides the newest calls that the candidate can affect again, with the
// active policy and with the candidate. Limits see the calls that were really
// made, so nothing is simulated. It changes and sends nothing.
func (s *Server) dryRun(w http.ResponseWriter, r *http.Request, _ identity.Principal) {
	found, ok := s.compare(w, r)
	if !ok {
		return
	}
	out := struct {
		candidateBody
		Examined []dryRunAccess `json:"examined"`
		Same     int            `json:"same"`
		Stricter int            `json:"stricter"`
		Wider    int            `json:"wider"`
		Calls    []dryRunCall   `json:"calls"`
		Omitted  int            `json:"omitted"`
	}{candidateBody: found.body, Examined: []dryRunAccess{}, Calls: []dryRunCall{}}
	var of []ports.Access
	at := map[ports.Access]int{}
	asked, counted := map[uuid.UUID]bool{}, map[ports.Access]bool{}
	for _, c := range found.changes {
		for _, id := range c.Agents {
			a := ports.Access{Agent: id, Integration: c.Integration, Tool: c.Tool}
			if _, known := at[a]; !known {
				at[a], asked[id] = len(of), true
				counted[a] = found.active.Limits(id, c.Integration, c.Tool) || found.next.Limits(id, c.Integration, c.Tool)
				of = append(of, a)
				out.Examined = append(out.Examined, dryRunAccess{Agent: found.names[id], Integration: found.names[c.Integration], Tool: c.Tool})
			}
		}
	}
	if len(of) == 0 {
		wire.JSON(w, http.StatusOK, out)
		return
	}
	calls, older, err := s.store.RecentCalls(r.Context(), of, counted, max(1, min(dryRunEach, dryRunTotal/len(of))), max(1, min(dryRunWithin, dryRunRead/len(asked))))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for i := range older {
		out.Examined[i].Older = older[i]
	}
	for _, c := range calls { // Newest first.
		tool := s.tools[c.Tool]
		access := &out.Examined[at[ports.Access{Agent: c.AgentID, Integration: c.IntegrationID, Tool: c.Tool}]]
		access.Calls++
		access.Since = model.Ptr(stamp(c.CreatedAt))
		in := rules.Input{AgentID: c.AgentID, IntegrationID: c.IntegrationID, Tool: c.Tool, Resource: c.Resource, Arguments: c.SafeSummary}
		used := func(map[model.Window]int) (map[model.Window]int, error) { return c.Used, nil }
		decide := func(p *policy.Compiled) policy.Verdict {
			v, _ := p.Decide(in, tool.Minimum, used)
			if v.Decision == model.RequireApproval && c.Workload {
				v.Decision, v.Reason = model.Deny, model.ReasonReviewUnsupported
			}
			if v.Decision != model.Deny && s.excluded(found.integrations[c.IntegrationID], c.Tool, c.SafeSummary) {
				v.Decision, v.Reason = model.Deny, model.ReasonResourceNotListed
			}
			return v
		}
		before, after := decide(found.active), decide(found.next)
		wider := after.Decision.Strictness() < before.Decision.Strictness()
		switch {
		case before.Decision == after.Decision:
			out.Same++
			continue
		case wider:
			out.Wider++
		default:
			out.Stricter++
		}
		state, reason := c.Current()
		out.Calls = append(out.Calls, dryRunCall{CallID: c.ID, At: stamp(c.CreatedAt), Agent: c.Agent, Integration: c.Integration, Tool: c.Tool, Resource: c.Resource,
			State: state, Reason: reason, ApprovalID: c.ApprovalID, Before: verdict(before), After: verdict(after), Widens: wider})
	}
	slices.SortStableFunc(out.Calls, func(a, b dryRunCall) int { return widerFirst(a.Widens, b.Widens) })
	if len(out.Calls) > dryRunListed {
		out.Omitted, out.Calls = len(out.Calls)-dryRunListed, out.Calls[:dryRunListed]
	}
	wire.JSON(w, http.StatusOK, out)
}

// invalidPolicy carries the problems found under the lock.
type invalidPolicy struct{ problems []policy.Problem }

func (e *invalidPolicy) Error() string { return "policy is invalid" }

func (s *Server) publish(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	tag, ok := precondition(w, r)
	if !ok {
		return
	}
	doc, ok := document(w, r)
	if !ok {
		return
	}
	next := model.PolicyRevision{PublisherID: &p.Person.ID}
	err := s.change(r.Context(), p, func(ctx context.Context, tx ports.ConfigTx, cfg model.Config) error {
		if model.RevisionLabel(cfg.ActiveRevision) != tag {
			return errStale
		}
		agents, integrations, err := tx.References(ctx)
		if err != nil {
			return err
		}
		if problems := policy.Check(doc, s.registry, policy.References{Agents: set(agents), Integrations: set(integrations), Tools: s.tools}); len(problems) > 0 {
			return &invalidPolicy{problems}
		}
		next.Revision = cfg.ActiveRevision + 1
		if next.Content, next.Digest, err = policy.Encode(doc); err != nil {
			return err
		}
		if err := tx.InsertPolicy(ctx, next, doc.ID, doc.Schema, len(doc.Rules)); err != nil {
			return err
		}
		return s.record(ctx, tx, p, model.Event{Kind: model.KindPolicyPublished, PolicyRevision: &next.Revision, PolicyDigest: &next.Digest,
			SafeSummary: map[string]any{"rule_count": len(doc.Rules)}})
	})
	if v, ok := errors.AsType[*invalidPolicy](err); ok {
		wire.JSON(w, http.StatusUnprocessableEntity, map[string]any{"reason": "policy_invalid", "problems": v.problems})
		return
	}
	if err != nil {
		s.answerError(w, r, err)
		return
	}
	s.answerPolicy(w, r, http.StatusCreated, next.Revision)
}
