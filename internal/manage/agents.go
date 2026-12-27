package manage

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/wire"
)

// MaxAgentToken is the longest lifetime of a REST agent credential.
const MaxAgentToken = 24 * time.Hour

// MaxRenewableDays is the longest time for which an agent may replace its own
// token. The database has the same bound.
const MaxRenewableDays = 90

var agentName = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)

type agentBody struct {
	ID          uuid.UUID        `json:"id"`
	Name        string           `json:"name"`
	Status      string           `json:"status"`
	OwnerID     uuid.UUID        `json:"owner_id"`
	Owner       string           `json:"owner"`
	Epoch       int              `json:"epoch"`
	ETag        string           `json:"etag"`
	CreatedAt   string           `json:"created_at"`
	LastCallAt  *string          `json:"last_call_at"`
	Credentials []credentialBody `json:"credentials"`
	Access      []accessBody     `json:"access"`
}

type credentialBody struct {
	ID        uuid.UUID `json:"id"`
	Kind      string    `json:"kind"`
	Hint      string    `json:"hint"`
	ExpiresAt *string   `json:"expires_at"`
	// RenewableUntil is the last moment of every token that the agent gets for
	// this one. Without it only an operator can replace it.
	RenewableUntil *string `json:"renewable_until"`
	State          string  `json:"state"`
}

type accessBody struct {
	Integration string      `json:"integration"`
	Tool        string      `json:"tool"`
	Verdict     verdictBody `json:"verdict"`
	// Depends means that the verdict is the most that some request may get and
	// that others get less.
	Depends bool `json:"depends_on_request"`
}

type verdictBody struct {
	Decision model.Decision `json:"decision"`
	Reason   model.Reason   `json:"reason"`
	Rule     *string        `json:"rule"`
}

func verdict(v policy.Verdict) verdictBody {
	out := verdictBody{Decision: v.Decision, Reason: v.Reason}
	if v.Rule != "" {
		out.Rule = &v.Rule
	}
	return out
}

// inventory is the configuration needed to explain access.
type inventory struct {
	revision     int
	policy       *policy.Compiled
	integrations []ports.IntegrationRecord
}

func (s *Server) inventoryView(ctx context.Context) (inventory, error) {
	active, err := s.store.PolicyByRevision(ctx, 0)
	if err != nil {
		return inventory{}, err
	}
	compiled, err := policy.Compile(active.Content, active.Digest, s.registry)
	if err != nil {
		return inventory{}, err
	}
	integrations, err := s.store.Integrations(ctx)
	return inventory{active.Revision, compiled, integrations}, err
}

func (s *Server) describeAgent(a ports.AgentRecord, inv inventory) agentBody {
	out := agentBody{ID: a.ID, Name: a.Slug, Status: "active", OwnerID: a.OwnerID, Owner: a.Owner, Epoch: a.Epoch,
		ETag: strconv.Itoa(a.Version), CreatedAt: stamp(a.CreatedAt), LastCallAt: stampPtr(a.LastCallAt),
		Credentials: []credentialBody{}, Access: []accessBody{}}
	if !a.Active {
		out.Status = "disabled"
	}
	for _, c := range a.Credentials {
		out.Credentials = append(out.Credentials, credentialBody{ID: c.ID, Kind: c.Kind, Hint: c.Hint, ExpiresAt: stampPtr(c.ExpiresAt), RenewableUntil: stampPtr(c.RenewableUntil), State: c.State})
	}
	for _, i := range inv.integrations {
		for _, t := range s.catalog.Tools() {
			if s.foreign(i.Connector, t.Name) {
				continue
			}
			o := policy.Outlook{Verdict: policy.Verdict{Decision: model.Deny, Reason: model.ReasonAgentInactive}}
			if a.Active {
				o = inv.policy.Outlook(a.ID, i.ID, t.Name, t.MinimumDecision)
			}
			out.Access = append(out.Access, accessBody{Integration: i.Slug, Tool: t.Name, Verdict: verdict(o.Verdict), Depends: o.Varies})
		}
	}
	return out
}

// owned limits a developer to agents they own.
func owned(p identity.Principal) *uuid.UUID {
	if p.Has(Analyst, Operator) {
		return nil
	}
	return &p.Person.ID
}

func (s *Server) agents(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	found, err := s.store.Agents(r.Context(), owned(p))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	inv, err := s.inventoryView(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items := []agentBody{}
	for _, a := range found {
		items = append(items, s.describeAgent(a, inv))
	}
	wire.JSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) agentByID(ctx context.Context, id uuid.UUID, ownedBy *uuid.UUID) (agentBody, error) {
	a, err := s.store.Agent(ctx, id)
	if err != nil {
		return agentBody{}, err
	}
	if ownedBy != nil && a.OwnerID != *ownedBy {
		return agentBody{}, ports.ErrNotFound
	}
	inv, err := s.inventoryView(ctx)
	if err != nil {
		return agentBody{}, err
	}
	return s.describeAgent(a, inv), nil
}

func (s *Server) agent(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	id, ok := pathID(w, r, "agent_id")
	if !ok {
		return
	}
	out, err := s.agentByID(r.Context(), id, owned(p))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	wire.JSON(w, http.StatusOK, out)
}

func (s *Server) people(w http.ResponseWriter, r *http.Request, _ identity.Principal) {
	found, err := s.store.People(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type personBody struct {
		ID          uuid.UUID `json:"id"`
		DisplayName string    `json:"display_name"`
		Roles       []string  `json:"roles"`
		Status      string    `json:"status"`
	}
	items := []personBody{}
	for _, p := range found {
		status := "active"
		if !p.Active {
			status = "disabled"
		}
		items = append(items, personBody{p.ID, p.DisplayName, p.Roles, status})
	}
	wire.JSON(w, http.StatusOK, map[string]any{"items": items})
}

// lifetime turns the requested hours into a duration.
func lifetime(hours *int) (time.Duration, bool) {
	if hours == nil {
		return MaxAgentToken, true
	}
	return time.Duration(*hours) * time.Hour, *hours >= 1 && *hours <= int(MaxAgentToken/time.Hour)
}

// renewable turns the requested days into a duration. Zero means that only an
// operator can replace the token.
func renewable(days int) (time.Duration, bool) {
	return time.Duration(days) * 24 * time.Hour, days >= 0 && days <= MaxRenewableDays
}

// issued describes a new token in the ledger.
func issued(summary map[string]any, days int) map[string]any {
	if days > 0 {
		summary["renewable_days"] = days
	}
	return summary
}

type issuedBody struct {
	Agent     agentBody `json:"agent"`
	Token     string    `json:"token"`
	ExpiresAt string    `json:"expires_at"`
}

var (
	errOwner     = &refused{http.StatusUnprocessableEntity, "unknown_owner"}
	errNameTaken = &refused{http.StatusConflict, "name_taken"}
)

func activeOwner(ctx context.Context, tx ports.ConfigTx, id uuid.UUID) error {
	ok, err := tx.ActivePerson(ctx, id)
	if err == nil && !ok {
		return errOwner
	}
	return err
}

func (s *Server) createAgent(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var in struct {
		Name     *string    `json:"name"`
		OwnerID  *uuid.UUID `json:"owner_id"`
		TTLHours *int       `json:"ttl_hours"`
		Days     int        `json:"renewable_days"`
	}
	if !readInto(w, r, &in) {
		return
	}
	ttl, ok := lifetime(in.TTLHours)
	again, allowed := renewable(in.Days)
	if !ok || !allowed || in.Name == nil || !agentName.MatchString(*in.Name) || in.OwnerID == nil {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	id, token := uuid.New(), identity.NewToken(identity.AgentPrefix)
	var expires time.Time
	err := s.change(r.Context(), p, func(ctx context.Context, tx ports.ConfigTx, _ model.Config) error {
		if err := activeOwner(ctx, tx, *in.OwnerID); err != nil {
			return err
		}
		if err := tx.InsertAgent(ctx, id, *in.Name, *in.OwnerID); err != nil {
			if errors.Is(err, ports.ErrConflict) {
				return errNameTaken
			}
			return err
		}
		var err error
		if expires, err = tx.InsertAgentCredential(ctx, uuid.New(), id, 1, token.KeyID, token.Digest, ttl, again); err != nil {
			return err
		}
		return s.record(ctx, tx, p, model.Event{Kind: model.KindAgentCreated, AgentID: &id,
			SafeSummary: issued(map[string]any{"owner_id": in.OwnerID.String(), "epoch": 1, "key_id": token.KeyID}, in.Days)})
	})
	if err != nil {
		s.answerError(w, r, err)
		return
	}
	s.answerIssued(w, r, http.StatusCreated, id, token, expires)
}

func (s *Server) answerIssued(w http.ResponseWriter, r *http.Request, status int, id uuid.UUID, token identity.Issued, expires time.Time) {
	agent, err := s.agentByID(r.Context(), id, nil)
	if err != nil {
		// The change is stored. The token is lost, so the operator must rotate.
		s.fail(w, r, err)
		return
	}
	wire.JSON(w, status, issuedBody{Agent: agent, Token: token.Raw, ExpiresAt: stamp(expires)})
}

// currentAgent loads an agent under the lock and compares its entity tag.
func currentAgent(ctx context.Context, tx ports.ConfigTx, id uuid.UUID, tag string) (ports.Agent, error) {
	a, version, err := tx.AgentVersion(ctx, id)
	if err == nil && strconv.Itoa(version) != tag {
		return a, errStale
	}
	return a, err
}

func (s *Server) rotateAgent(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	id, ok := pathID(w, r, "agent_id")
	if !ok {
		return
	}
	tag, ok := precondition(w, r)
	if !ok {
		return
	}
	var in struct {
		TTLHours *int `json:"ttl_hours"`
		Days     int  `json:"renewable_days"`
	}
	if !readInto(w, r, &in) {
		return
	}
	ttl, ok := lifetime(in.TTLHours)
	again, allowed := renewable(in.Days)
	if !ok || !allowed {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	token := identity.NewToken(identity.AgentPrefix)
	var expires time.Time
	err := s.change(r.Context(), p, func(ctx context.Context, tx ports.ConfigTx, _ model.Config) error {
		a, err := currentAgent(ctx, tx, id, tag)
		if err != nil {
			return err
		}
		a.Epoch++
		if err := tx.UpdateAgent(ctx, a); err != nil {
			return err
		}
		if expires, err = tx.InsertAgentCredential(ctx, uuid.New(), id, a.Epoch, token.KeyID, token.Digest, ttl, again); err != nil {
			return err
		}
		return s.record(ctx, tx, p, model.Event{Kind: model.KindAgentRotated, AgentID: &id,
			SafeSummary: issued(map[string]any{"epoch": a.Epoch, "key_id": token.KeyID}, in.Days)})
	})
	if err != nil {
		s.answerError(w, r, err)
		return
	}
	s.answerIssued(w, r, http.StatusOK, id, token, expires)
}

func (s *Server) patchAgent(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	id, ok := pathID(w, r, "agent_id")
	if !ok {
		return
	}
	tag, ok := precondition(w, r)
	if !ok {
		return
	}
	var in struct {
		Status  *string    `json:"status"`
		OwnerID *uuid.UUID `json:"owner_id"`
	}
	if !readInto(w, r, &in) {
		return
	}
	if (in.Status == nil && in.OwnerID == nil) || (in.Status != nil && *in.Status != "active" && *in.Status != "disabled") {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	err := s.change(r.Context(), p, func(ctx context.Context, tx ports.ConfigTx, _ model.Config) error {
		a, err := currentAgent(ctx, tx, id, tag)
		if err != nil {
			return err
		}
		var events []model.Event
		if in.Status != nil && a.Active != (*in.Status == "active") {
			a.Active = !a.Active
			kind := model.KindAgentDisabled
			if a.Active {
				kind = model.KindAgentEnabled
			}
			events = append(events, model.Event{Kind: kind, AgentID: &id, SafeSummary: map[string]any{"epoch": a.Epoch}})
		}
		if in.OwnerID != nil && a.OwnerID != *in.OwnerID {
			if err := activeOwner(ctx, tx, *in.OwnerID); err != nil {
				return err
			}
			events = append(events, model.Event{Kind: model.KindAgentOwnerChanged, AgentID: &id,
				SafeSummary: map[string]any{"owner_id": in.OwnerID.String(), "previous_owner_id": a.OwnerID.String()}})
			a.OwnerID = *in.OwnerID
		}
		if len(events) == 0 {
			return nil
		}
		if err := tx.UpdateAgent(ctx, a); err != nil {
			return err
		}
		for _, e := range events {
			if err := s.record(ctx, tx, p, e); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.answerError(w, r, err)
		return
	}
	out, err := s.agentByID(r.Context(), id, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	wire.JSON(w, http.StatusOK, out)
}
