// Package gateway is the REST transport for agents. It decodes and maps, and
// leaves every decision to enforcement.
package gateway

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"
	"uuid"

	"golang.org/x/time/rate"

	"github.com/Bol-F/Aegis/internal/enforce"
	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
	"github.com/Bol-F/Aegis/internal/telemetry"
	"github.com/Bol-F/Aegis/internal/wire"
)

// BodyLimit is the largest accepted request body.
const BodyLimit = 16 << 10

// ApprovalHeader resumes a reviewed call.
const ApprovalHeader = "Aegis-Approval-ID"

// Enforcer decides requests.
type Enforcer interface {
	Submit(ctx context.Context, caller model.Caller, req enforce.Request) enforce.Result
	Reject(ctx context.Context, caller model.Caller, request uuid.UUID, code string)
	Status(ctx context.Context, caller model.Caller, id uuid.UUID) (model.Call, error)
	Renew(ctx context.Context, caller model.Caller, request uuid.UUID) (enforce.Renewal, model.Reason)
}

// Authenticator verifies agent tokens.
type Authenticator interface {
	Authenticate(ctx context.Context, bearer string) (model.Caller, error)
}

// Limits bounds the work one process accepts.
type Limits struct {
	Concurrent int
	PerSecond  float64
	Burst      int
	// AuthDeadline bounds the credential lookup.
	AuthDeadline time.Duration
}

// Gateway serves the agent listener.
type Gateway struct {
	auth    Authenticator
	enforce Enforcer
	catalog ports.Catalog
	quota   *Quota
	slots   chan struct{}
	limits  Limits
	metrics *telemetry.Metrics
}

// New returns a Gateway.
func New(auth Authenticator, enforcer Enforcer, catalog ports.Catalog, limits Limits, metrics *telemetry.Metrics) *Gateway {
	return &Gateway{auth: auth, enforce: enforcer, catalog: catalog, limits: limits, metrics: metrics,
		quota: NewQuota(limits.PerSecond, limits.Burst), slots: make(chan struct{}, limits.Concurrent)}
}

// Register adds the REST routes.
func (g *Gateway) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/calls", g.postCall)
	mux.HandleFunc("/v1/calls", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", http.MethodPost)
		wire.Fail(w, http.StatusMethodNotAllowed, model.ReasonMethodNotAllowed)
	})
	mux.HandleFunc("GET /v1/calls/{call_id}", g.getCall)
	mux.HandleFunc("POST /v1/token", g.postToken)
	mux.HandleFunc("/v1/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", http.MethodPost)
		wire.Fail(w, http.StatusMethodNotAllowed, model.ReasonMethodNotAllowed)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		wire.Fail(w, http.StatusNotFound, model.ReasonNotFound)
	})
}

// authenticate applies the credential and quota checks in the documented order. It answers the request itself when it returns false.
func (g *Gateway) authenticate(w http.ResponseWriter, r *http.Request) (caller model.Caller, ok bool) {
	ctx, cancel := context.WithTimeout(r.Context(), g.limits.AuthDeadline)
	defer cancel()
	caller, err := g.auth.Authenticate(ctx, wire.Bearer(r))
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		g.metrics.Count(telemetry.Unauthenticated)
		w.Header().Set("WWW-Authenticate", `Bearer realm="aegis"`)
		wire.Fail(w, http.StatusUnauthorized, model.ReasonUnauthenticated)
		return caller, false
	case errors.Is(err, ports.ErrBusy):
		g.metrics.Count(telemetry.Overloaded)
		wire.Fail(w, http.StatusServiceUnavailable, model.ReasonOverloaded)
		return caller, false
	case err != nil:
		wire.StorageFailed(r.Context(), g.metrics)
		wire.Fail(w, http.StatusServiceUnavailable, model.ReasonStorageUnavailable)
		return caller, false
	}
	if !g.Allow(caller.AgentID) {
		w.Header().Set("Retry-After", "1")
		wire.Fail(w, http.StatusTooManyRequests, model.ReasonRateLimited)
		return caller, false
	}
	return caller, true
}

// Allow applies the agent's quota. Every transport shares it, so an agent
// gains nothing by switching between them.
func (g *Gateway) Allow(agent uuid.UUID) bool {
	ok := g.quota.Allow(agent)
	if !ok {
		g.metrics.Count(telemetry.RateLimited)
	}
	return ok
}

// Slot takes one of the shared concurrency slots. A request takes it only once
// its body has arrived, so a slow sender holds nothing that others need.
func (g *Gateway) Slot() (release func(), ok bool) {
	select {
	case g.slots <- struct{}{}:
		return func() { <-g.slots }, true
	default:
		g.metrics.Count(telemetry.Overloaded)
		return nil, false
	}
}

func (g *Gateway) slot(w http.ResponseWriter) (release func(), ok bool) {
	if release, ok = g.Slot(); !ok {
		wire.Fail(w, http.StatusServiceUnavailable, model.ReasonOverloaded)
	}
	return release, ok
}

// getCall returns the safe status of the caller's own call.
func (g *Gateway) getCall(w http.ResponseWriter, r *http.Request) {
	caller, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	release, ok := g.slot(w)
	if !ok {
		return
	}
	defer release()
	if !caller.Active {
		wire.Fail(w, http.StatusForbidden, model.ReasonAgentInactive)
		return
	}
	id, err := parseUUID(r.PathValue("call_id"))
	if err != nil {
		wire.Fail(w, http.StatusNotFound, model.ReasonNotFound)
		return
	}
	call, err := g.enforce.Status(r.Context(), caller, id)
	switch {
	case errors.Is(err, ports.ErrNotFound):
		wire.Fail(w, http.StatusNotFound, model.ReasonNotFound)
	case errors.Is(err, ports.ErrBusy):
		g.metrics.Count(telemetry.Overloaded)
		wire.Fail(w, http.StatusServiceUnavailable, model.ReasonOverloaded)
	case err != nil:
		wire.StorageFailed(r.Context(), g.metrics)
		wire.Fail(w, http.StatusServiceUnavailable, model.ReasonStorageUnavailable)
	default:
		wire.JSON(w, http.StatusOK, describe(call))
	}
}

// postToken gives the caller a new token for the one it presents. The request has
// no body, so nothing in it can ask for more.
func (g *Gateway) postToken(w http.ResponseWriter, r *http.Request) {
	caller, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	release, ok := g.slot(w)
	if !ok {
		return
	}
	defer release()
	renewed, reason := g.enforce.Renew(r.Context(), caller, wire.RequestID(r.Context()))
	if reason != "" {
		if reason == model.ReasonRateLimited {
			w.Header().Set("Retry-After", strconv.Itoa(int(enforce.RenewalPause.Seconds())))
		}
		g.answer(w, enforce.Result{Reason: reason})
		return
	}
	wire.JSON(w, http.StatusOK, struct {
		Token          string `json:"token"`
		ExpiresAt      string `json:"expires_at"`
		RenewableUntil string `json:"renewable_until"`
	}{renewed.Token, renewed.ExpiresAt.UTC().Format(model.TimeFormat), renewed.Until.UTC().Format(model.TimeFormat)})
}

func (g *Gateway) postCall(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if err := wire.CheckJSON(r, BodyLimit); err != nil {
		g.refuseBody(w, err)
		return
	}
	// Only a known agent within its quota may make the gateway wait for a body.
	caller, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	body, err := wire.ReadJSON(w, r, BodyLimit)
	if err != nil {
		g.refuseBody(w, err)
		return
	}
	release, ok := g.slot(w)
	if !ok {
		return
	}
	defer release()
	req, err := g.decode(r, body)
	if err != nil {
		g.enforce.Reject(r.Context(), caller, wire.RequestID(r.Context()), strict.Code(err))
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	res := g.enforce.Submit(r.Context(), caller, req)
	g.answer(w, res)
	g.metrics.Observe(time.Since(started), res.Target)
}

func (g *Gateway) refuseBody(w http.ResponseWriter, err error) {
	g.metrics.Count(telemetry.BodyRefused)
	switch {
	case errors.Is(err, wire.ErrTooLarge):
		wire.Fail(w, http.StatusRequestEntityTooLarge, model.ReasonBodyTooLarge)
	case errors.Is(err, wire.ErrMediaType):
		wire.Fail(w, http.StatusUnsupportedMediaType, model.ReasonUnsupportedMedia)
	default:
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
	}
}

var (
	slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// decode validates the whole request. Identity never comes from here.
func (g *Gateway) decode(r *http.Request, body []byte) (enforce.Request, error) {
	key, ok := wire.Single(r, "Idempotency-Key")
	retry, err := parseUUID(key)
	if !ok || err != nil {
		return enforce.Request{}, strict.Fail(strict.BadRetryKey)
	}
	var in struct {
		IntegrationID *string        `json:"integration_id"`
		Tool          *string        `json:"tool"`
		Arguments     jsontext.Value `json:"arguments"`
	}
	if err := strict.Decode(body, &in); err != nil {
		return enforce.Request{}, err
	}
	if in.IntegrationID == nil || in.Tool == nil || in.Arguments == nil || in.Arguments.Kind() != '{' {
		return enforce.Request{}, strict.Fail(strict.InvalidValue)
	}
	if !slugPattern.MatchString(*in.IntegrationID) {
		return enforce.Request{}, strict.Fail(strict.UnknownIntegration)
	}
	tool, ok := g.catalog.Tool(*in.Tool)
	if !ok {
		return enforce.Request{}, strict.Fail(strict.UnknownTool)
	}
	args, err := tool.Decode(in.Arguments)
	if err != nil {
		return enforce.Request{}, err
	}
	approval := uuid.Nil()
	if value, ok := wire.Single(r, ApprovalHeader); !ok || value != "" {
		if approval, err = parseUUID(value); !ok || err != nil {
			return enforce.Request{}, strict.Fail(strict.BadApprovalID)
		}
	}
	return enforce.Request{RequestID: wire.RequestID(r.Context()), RetryKey: retry, IntegrationSlug: *in.IntegrationID, Tool: tool, Args: args, ApprovalID: approval}, nil
}

// parseUUID accepts only the canonical text form of a non-nil UUID.
func parseUUID(s string) (uuid.UUID, error) {
	if !uuidPattern.MatchString(s) {
		return uuid.Nil(), errors.New("not a UUID")
	}
	id, err := uuid.Parse(s)
	if err == nil && id == uuid.Nil() {
		err = errors.New("nil UUID")
	}
	return id, err
}

// callBody is the documented result shape.
type callBody struct {
	CallID         uuid.UUID       `json:"call_id"`
	Decision       model.Decision  `json:"decision"`
	State          model.CallState `json:"state"`
	Reason         model.Reason    `json:"reason"`
	PolicyRevision string          `json:"policy_revision"`
	Replayed       bool            `json:"replayed,omitzero"`
	Result         map[string]any  `json:"result,omitempty"`
	ApprovalID     *uuid.UUID      `json:"approval_id,omitempty"`
	ExpiresAt      string          `json:"expires_at,omitempty"`
	StatusURL      string          `json:"status_url,omitempty"`
}

// describe never says who reviewed a call or why.
func describe(c model.Call) callBody {
	out := callBody{CallID: c.ID, Decision: c.Decision, State: c.State, Reason: c.Reason, PolicyRevision: model.RevisionLabel(c.PolicyRevision), ApprovalID: c.ApprovalID}
	if c.State == model.StatePending || c.State == model.StateApproved {
		out.ExpiresAt, out.StatusURL = c.ApprovalExpiresAt.UTC().Format(model.TimeFormat), "/v1/calls/"+c.ID.String()
	}
	return out
}

func (g *Gateway) answer(w http.ResponseWriter, res enforce.Result) {
	if res.Call == nil {
		if res.Reason == model.ReasonUnauthenticated {
			w.Header().Set("WWW-Authenticate", `Bearer realm="aegis"`)
			g.metrics.Count(telemetry.Unauthenticated)
		}
		wire.Fail(w, RefusalStatus(res.Reason), res.Reason)
		return
	}
	body := describe(*res.Call)
	// A repeated denial is identical to the first one.
	body.Replayed, body.Result = res.Replayed && res.Call.State != model.StateDenied, res.Output
	wire.JSON(w, CallStatus(*res.Call), body)
}

// RefusalStatus maps a refusal without a stored decision.
func RefusalStatus(reason model.Reason) int {
	switch reason {
	case model.ReasonInvalidRequest:
		return http.StatusBadRequest
	case model.ReasonUnauthenticated:
		return http.StatusUnauthorized
	case model.ReasonAgentInactive, model.ReasonNotRenewable:
		return http.StatusForbidden
	case model.ReasonIdempotencyMismatch, model.ReasonRetryWindowElapsed, model.ReasonApprovalMismatch, model.ReasonReviewPending, model.ReasonWriteUnresolved:
		return http.StatusConflict
	case model.ReasonTooManyPending, model.ReasonRateLimited:
		return http.StatusTooManyRequests
	default:
		return http.StatusServiceUnavailable
	}
}

// CallStatus maps a stored call to the documented HTTP status.
func CallStatus(c model.Call) int {
	switch c.State {
	case model.StateDenied, model.StateRejected:
		return http.StatusForbidden
	case model.StateSucceeded:
		return http.StatusOK
	case model.StateReconciled:
		if c.Reason == model.ReasonEffectConfirmed {
			return http.StatusOK
		}
		// Whoever repeats the write must not take it for done.
		return http.StatusBadGateway
	case model.StatePending, model.StateApproved:
		return http.StatusAccepted
	case model.StateExpired:
		return http.StatusGone
	case model.StateInvalidated:
		return http.StatusConflict
	case model.StateDispatching:
		switch c.Reason {
		case model.ReasonOutcomeUnknown:
			return http.StatusGatewayTimeout
		case model.ReasonStorageUnavailable:
			return http.StatusServiceUnavailable
		}
		return http.StatusAccepted
	case model.StateFailed:
		switch c.Reason {
		case model.ReasonTargetTimeout:
			return http.StatusGatewayTimeout
		case model.ReasonTargetConflict:
			return http.StatusConflict
		}
		return http.StatusBadGateway
	case model.StateAbandoned:
		return http.StatusBadGateway
	case model.StateUnknown:
		return http.StatusGatewayTimeout
	default:
		return http.StatusServiceUnavailable
	}
}

// Quota limits each agent. Entries exist only for authenticated agents, so the
// map is bounded by the number of registered agents.
type Quota struct {
	mu        sync.Mutex
	perSecond rate.Limit
	burst     int
	agents    map[uuid.UUID]*rate.Limiter
}

// NewQuota returns a quota with the given rate and burst.
func NewQuota(perSecond float64, burst int) *Quota {
	return &Quota{perSecond: rate.Limit(perSecond), burst: burst, agents: map[uuid.UUID]*rate.Limiter{}}
}

// Allow takes one token for the agent.
func (q *Quota) Allow(agent uuid.UUID) bool {
	q.mu.Lock()
	limiter, ok := q.agents[agent]
	if !ok {
		limiter = rate.NewLimiter(q.perSecond, q.burst)
		q.agents[agent] = limiter
	}
	q.mu.Unlock()
	return limiter.Allow()
}
