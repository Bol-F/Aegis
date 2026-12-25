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

type changeBody struct {
	Agent       string      `json:"agent"`
	Integration string      `json:"integration"`
	Tool        string      `json:"tool"`
	Before      verdictBody `json:"before"`
	After       verdictBody `json:"after"`
	Widens      bool        `json:"widens"`
}

// preview compares decisions. It reads configuration and changes nothing.
func (s *Server) preview(w http.ResponseWriter, r *http.Request, _ identity.Principal) {
	doc, ok := document(w, r)
	if !ok {
		return
	}
	_, agents, integrations, err := s.labels(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	refs := policy.References{Agents: map[uuid.UUID]bool{}, Integrations: map[uuid.UUID]bool{}, Tools: s.tools}
	var who, where []uuid.UUID
	names := map[uuid.UUID]string{}
	for _, a := range agents {
		refs.Agents[a.ID], names[a.ID] = true, a.Slug
		who = append(who, a.ID)
	}
	for _, i := range integrations {
		refs.Integrations[i.ID], names[i.ID] = true, i.Slug
		where = append(where, i.ID)
	}
	active, err := s.inventoryView(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The baseline is part of the answer. Publishing with its tag then fails if
	// another policy became active after this comparison.
	type baseline struct {
		Revision string `json:"revision"`
		ETag     string `json:"etag"`
	}
	label := model.RevisionLabel(active.revision)
	out := struct {
		Valid        bool             `json:"valid"`
		Problems     []policy.Problem `json:"problems"`
		Changes      []changeBody     `json:"changes"`
		ComparedWith baseline         `json:"compared_with"`
	}{Problems: policy.Check(doc, s.registry, refs), Changes: []changeBody{}, ComparedWith: baseline{label, label}}
	if len(out.Problems) > 0 {
		wire.JSON(w, http.StatusOK, out)
		return
	}
	out.Valid, out.Problems = true, []policy.Problem{}
	content, digest, err := policy.Encode(doc)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	next, err := policy.Compile(content, digest, s.registry)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, c := range policy.Compare(active.policy, next, who, where, s.tools) {
		for _, agent := range c.Agents {
			out.Changes = append(out.Changes, changeBody{Agent: names[agent], Integration: names[c.Integration], Tool: c.Tool,
				Before: verdict(c.Before), After: verdict(c.After), Widens: c.Widens()})
		}
	}
	slices.SortStableFunc(out.Changes, func(a, b changeBody) int {
		if a.Widens != b.Widens {
			if a.Widens {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.After.Decision.Strictness(), b.After.Decision.Strictness())
	})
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
