// Package enforce makes and records the decision for every tool call. It is
// the only package that may dispatch.
package enforce

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy"
	"github.com/Bol-F/Aegis/internal/policy/rules"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/review"
	"github.com/Bol-F/Aegis/internal/strict"
	"github.com/Bol-F/Aegis/internal/telemetry"
)

// RetryWindow is how long a retry key returns its stored result.
const RetryWindow = 24 * time.Hour

// Config holds the fixed parts of a Service.
type Config struct {
	Tenant     uuid.UUID
	BindingKey []byte
	// Deadline bounds admission and each evidence transaction.
	Deadline time.Duration
	// Dispatches bounds how many target requests may be active at once. One
	// agent can use half of them.
	Dispatches int
	// Gate is nil if independent checkpoints are not required.
	Gate *evidence.Gate
	// Review holds the deadlines of a new review.
	Review review.Times
	// Notify puts every new review into the outbox of notifications.
	Notify bool
}

// Service is the enforcement core.
type Service struct {
	cfg        Config
	store      ports.EnforceStore
	connectors ports.Connectors
	registry   *rules.Registry
	ledger     *evidence.Writer
	metrics    *telemetry.Metrics
	log        *slog.Logger
	bindID     string
	slots      *slots
	door       door

	mu sync.Mutex
	// unsent waits for the next recovery pass. A restart leaves these
	// reservations to the sweep.
	unsent []unsent
	// doubtful are writes that perhaps became unknown. The commit was not
	// confirmed, so the log says nothing about them yet.
	doubtful []model.Call
}

// New returns a Service.
func New(cfg Config, store ports.EnforceStore, connectors ports.Connectors, registry *rules.Registry, ledger *evidence.Writer, metrics *telemetry.Metrics, log *slog.Logger) (*Service, error) {
	if len(cfg.BindingKey) != 32 || cfg.Deadline <= 0 || cfg.Dispatches < 1 || cfg.Tenant == uuid.Nil() || !cfg.Review.Valid() {
		return nil, errors.New("enforcement needs a tenant, a 32-byte binding key, a deadline, a dispatch limit and the times of a review")
	}
	return &Service{cfg: cfg, store: store, connectors: connectors, registry: registry, ledger: ledger, metrics: metrics, log: log,
		bindID: evidence.KeyID(cfg.BindingKey), slots: newSlots(cfg.Dispatches)}, nil
}

// Request is one validated intent.
type Request struct {
	RequestID       uuid.UUID
	RetryKey        uuid.UUID
	IntegrationSlug string
	Tool            ports.Tool
	Args            model.Arguments
	// ApprovalID resumes a reviewed call. It is nil for an ordinary request.
	ApprovalID uuid.UUID
	// NoReview is set by a transport that cannot return for a decision. A call
	// that needs a review is then denied.
	NoReview bool
}

// Result is what a caller may learn about its request.
type Result struct {
	// Call is nil if the request was refused without a stored decision.
	Call *model.Call
	// Reason is set when Call is nil.
	Reason   model.Reason
	Replayed bool
	// Output holds approved target fields of a fresh success.
	Output map[string]any
	// Target is the time spent waiting for the target.
	Target time.Duration
}

// refusal ends a transaction with a rejection that is recorded separately.
type refusal struct {
	reason model.Reason
	code   string
}

func (r *refusal) Error() string { return "refused: " + r.code }

func refuse(reason model.Reason) error { return &refusal{reason, string(reason)} }

// closedError means that nothing may be dispatched at the moment. It is not a
// decision about the request.
type closedError struct{ reason model.Reason }

func (c *closedError) Error() string { return "dispatch closed: " + string(c.reason) }

// errPermit means that policy allowed something that cannot be dispatched.
var errPermit = errors.New("permit without a dispatch path")

// errUnauthenticated means that a credential stopped being valid.
var errUnauthenticated = errors.New("credential no longer valid")

// errPolicy means that no usable policy is active.
var errPolicy = errors.New("no usable active policy")

// admission is the committed outcome of the first transaction.
type admission struct {
	Result
	// permit is set only if this request reserved the dispatch.
	permit *permit
}

// Submit decides one request and records the decision before acting on it.
func (s *Service) Submit(ctx context.Context, caller model.Caller, req Request) Result {
	// Taken before the reservation, so it can only overstate its age.
	started := time.Now()
	admitCtx, cancel := context.WithTimeout(ctx, s.cfg.Deadline)
	defer cancel()
	var out admission
	err := s.store.InTx(admitCtx, func(ctx context.Context, tx ports.EnforceTx) error {
		var err error
		out, err = s.admit(ctx, tx, caller, req)
		return err
	})
	if out.permit != nil {
		defer out.permit.release()
	}
	if err != nil {
		if out.permit != nil && errors.Is(err, ports.ErrCommitUncertain) {
			s.withdraw(context.WithoutCancel(ctx), out.permit.call)
		}
		return s.fail(ctx, caller, req, err)
	}
	if out.permit == nil {
		return out.Result
	}
	// The caller may leave now, but a reserved call must still get an outcome.
	return s.dispatch(context.WithoutCancel(ctx), started, out.permit)
}

func (s *Service) admit(ctx context.Context, tx ports.EnforceTx, caller model.Caller, req Request) (out admission, err error) {
	cfg, err := tx.LockConfig(ctx)
	if err != nil {
		return out, err
	}
	if cfg.BindingKeyID != s.bindID {
		// The key was replaced, or another database is in the place of the first.
		return out, fmt.Errorf("the action binding key does not match the database: %w", ports.ErrUnavailable)
	}
	agent, err := tx.Agent(ctx, caller.AgentID)
	if err != nil {
		return out, err
	}
	usable, err := tx.CredentialUsable(ctx, caller.CredentialID, caller.AgentID)
	if err != nil {
		return out, err
	}
	if !usable || agent.Epoch != caller.Epoch {
		return out, errUnauthenticated
	}
	integration, err := tx.Integration(ctx, req.IntegrationSlug)
	if errors.Is(err, ports.ErrNotFound) {
		return out, &refusal{model.ReasonInvalidRequest, strict.UnknownIntegration}
	}
	if err != nil {
		return out, err
	}
	fingerprint, err := s.fingerprint(caller.AgentID, integration.ID, req.Tool.Name, req.Args)
	if err != nil {
		return out, err
	}
	retry := retryDigest(caller.AgentID, req.RetryKey)

	stored, err := tx.CallByRetryKey(ctx, caller.AgentID, retry)
	if err == nil {
		if out.Result, err = s.replay(stored, agent, fingerprint, cfg.DatabaseTime); err != nil || req.ApprovalID == uuid.Nil() {
			return out, err
		}
		return s.resume(ctx, tx, admitted{cfg, caller, agent, integration, req}, stored.ID)
	}
	if !errors.Is(err, ports.ErrNotFound) {
		return out, err
	}
	if req.ApprovalID != uuid.Nil() {
		// A grant belongs to the call that asked for it, never to a new one.
		return out, refuse(model.ReasonApprovalMismatch)
	}

	revision, verdict, err := s.evaluate(ctx, tx, admitted{cfg, caller, agent, integration, req}, tx.Used)
	if err != nil {
		return out, err
	}
	if verdict.Decision == model.RequireApproval && req.NoReview {
		verdict.Decision, verdict.Reason = model.Deny, model.ReasonReviewUnsupported
	}
	if verdict.Decision != model.Deny && s.excluded(integration, req) {
		verdict.Decision, verdict.Reason = model.Deny, model.ReasonResourceNotListed
	}
	state, kind := model.StateDenied, model.KindCallDenied
	var ready *permit
	switch verdict.Decision {
	case model.Deny:
	case model.Allow:
		if ready, err = s.prepare(agent.ID, cfg, integration, req.Tool); err != nil {
			return out, err
		}
		defer func() {
			if out.permit == nil {
				ready.release()
			}
		}()
		state, kind = model.StateDispatching, model.KindCallPermitted
	default:
		if err := s.dispatchable(cfg, integration, req.Tool); err != nil {
			return out, err
		}
		if err := s.room(ctx, tx, integration.ID, req.Tool.Resource(req.Args.Summary()), agent.ID); err != nil {
			if _, refused := errors.AsType[*refusal](err); refused {
				// An equal request may have stored its call while this one waited.
				// Its open review is then the answer and not an obstacle.
				stored, missing := tx.CallByRetryKey(ctx, caller.AgentID, retry)
				if missing == nil {
					out.Result, err = s.replay(stored, agent, fingerprint, cfg.DatabaseTime)
				} else if !errors.Is(missing, ports.ErrNotFound) {
					err = missing
				}
			}
			return out, err
		}
		state, kind, verdict.Reason = model.StatePending, model.KindApprovalRequested, model.ReasonApprovalRequired
	}
	call := model.Call{
		ID: uuid.New(), AgentID: agent.ID, CredentialID: caller.CredentialID, CredentialEpoch: caller.Epoch,
		RetryDigest: retry, Fingerprint: fingerprint, BindingKeyID: s.bindID,
		Tool: req.Tool.Name, Effect: req.Tool.Effect, Resource: req.Tool.Resource(req.Args.Summary()), Summary: req.Args.Summary(),
		IntegrationID: integration.ID, IntegrationSlug: integration.Slug, IntegrationRevision: integration.Revision,
		PolicyRevision: revision.Revision, PolicyDigest: revision.Digest, Generation: cfg.Generation,
		State: state, Decision: verdict.Decision, Reason: verdict.Reason, MatchedRules: orEmpty(verdict.Matched),
		RequestID: req.RequestID,
	}
	inserted, dispatched, err := tx.InsertCall(ctx, call)
	if errors.Is(err, ports.ErrReviewOpen) {
		return out, refuse(model.ReasonReviewPending)
	}
	if err != nil {
		return out, err
	}
	if !inserted {
		// A concurrent duplicate committed first. Read it in a new statement.
		stored, err := tx.CallByRetryKey(ctx, caller.AgentID, retry)
		if err != nil {
			return out, err
		}
		out.Result, err = s.replay(stored, agent, fingerprint, cfg.DatabaseTime)
		return out, err
	}
	call.DispatchedAt = dispatched
	if state == model.StatePending {
		if call, err = s.request(ctx, tx, call, agent, integration, req.Args); err != nil {
			return out, err
		}
	}
	if err := s.ledger.Append(ctx, tx, callEvent(call, kind, req.RequestID)); err != nil {
		return out, err
	}
	out.Call = &call
	if ready != nil {
		ready.bind(s.cfg.Tenant, call, req.Args)
		out.permit = ready
	}
	return out, nil
}

// excluded reports whether the operator's list for the target leaves out the
// object of a request. A target that cannot be reached at all has its own answer.
func (s *Service) excluded(integration ports.Integration, req Request) bool {
	return s.connectors.Enabled(integration, req.Tool.Name) && !s.connectors.Lists(integration, req.Tool.Name, req.Args)
}

// active loads the active policy.
func (s *Service) active(ctx context.Context, tx ports.EnforceTx, cfg model.Config) (model.PolicyRevision, *policy.Compiled, error) {
	if cfg.ActiveRevision == 0 {
		return model.PolicyRevision{}, nil, errPolicy
	}
	revision, err := tx.Policy(ctx, cfg.ActiveRevision)
	if errors.Is(err, ports.ErrNotFound) {
		return revision, nil, errPolicy
	}
	if err != nil {
		return revision, nil, err
	}
	compiled, err := policy.Compile(revision.Content, revision.Digest, s.registry)
	if err != nil {
		return revision, nil, errPolicy
	}
	return revision, compiled, nil
}

// counter returns how many calls of an agent count in each window.
type counter func(ctx context.Context, agent, integration uuid.UUID, tool string, most map[model.Window]int) (map[model.Window]int, error)

// evaluate applies the active policy to one request. The calls are counted here
// and not in a matcher.
func (s *Service) evaluate(ctx context.Context, tx ports.EnforceTx, in admitted, used counter) (model.PolicyRevision, policy.Verdict, error) {
	revision, compiled, err := s.active(ctx, tx, in.cfg)
	if err != nil || !in.agent.Active {
		return revision, policy.Verdict{Decision: model.Deny, Reason: model.ReasonAgentInactive}, err
	}
	tool, summary := in.req.Tool, in.req.Args.Summary()
	view := rules.Input{AgentID: in.agent.ID, IntegrationID: in.integration.ID, Tool: tool.Name, Resource: tool.Resource(summary), Arguments: in.req.Args.Fields()}
	verdict, err := compiled.Decide(view, tool.MinimumDecision, func(most map[model.Window]int) (map[model.Window]int, error) {
		return used(ctx, view.AgentID, view.IntegrationID, view.Tool, most)
	})
	return revision, verdict, err
}

// counted answers for a call that waited for its review. It took its place in
// every limit when it was asked for, so it is not counted again.
func counted(_ context.Context, _, _ uuid.UUID, _ string, most map[model.Window]int) (map[model.Window]int, error) {
	out := make(map[model.Window]int, len(most))
	for w := range most {
		out[w] = 0
	}
	return out, nil
}

// replay answers a repeated retry key from the stored call.
func (s *Service) replay(stored model.Call, agent ports.Agent, fingerprint []byte, now time.Time) (Result, error) {
	switch {
	case !agent.Active:
		return Result{}, &refusal{model.ReasonAgentInactive, string(model.ReasonAgentInactive)}
	case stored.BindingKeyID != s.bindID || !hmac.Equal(stored.Fingerprint, fingerprint):
		return Result{}, &refusal{model.ReasonIdempotencyMismatch, string(model.ReasonIdempotencyMismatch)}
	case now.Sub(stored.CreatedAt) > RetryWindow:
		return Result{}, &refusal{model.ReasonRetryWindowElapsed, string(model.ReasonRetryWindowElapsed)}
	}
	stored = stored.Effective()
	return Result{Call: &stored, Replayed: true}, nil
}

// fail turns an aborted transaction into a safe answer. It never invents a
// verdict.
func (s *Service) fail(ctx context.Context, caller model.Caller, req Request, err error) Result {
	if r, ok := errors.AsType[*refusal](err); ok {
		s.Reject(ctx, caller, req.RequestID, r.code)
		return Result{Reason: r.reason}
	}
	if c, ok := errors.AsType[*closedError](err); ok {
		s.metrics.Count(telemetry.DispatchRefused)
		return Result{Reason: c.reason}
	}
	switch {
	case errors.Is(err, errUnauthenticated):
		return Result{Reason: model.ReasonUnauthenticated}
	case errors.Is(err, errPolicy):
		s.metrics.Count(telemetry.PolicyUnavailable)
		s.log.Error("no usable active policy", "request_id", req.RequestID)
		return Result{Reason: model.ReasonPolicyUnavailable}
	case errors.Is(err, errPermit):
		s.metrics.Count(telemetry.UnexpectedPermit)
		s.log.Error("policy permitted a call that cannot be dispatched", "request_id", req.RequestID)
		return Result{Reason: model.ReasonDispatchDisabled}
	}
	return Result{Reason: s.storageReason(ctx, req.RequestID, err)}
}

func (s *Service) storageReason(ctx context.Context, request uuid.UUID, err error) model.Reason {
	switch {
	case errors.Is(err, ports.ErrBusy):
		s.metrics.Count(telemetry.Overloaded)
		return model.ReasonOverloaded
	case errors.Is(err, ports.ErrCommitUncertain):
		s.metrics.Count(telemetry.CommitUncertain)
		s.log.Error("commit outcome uncertain", "request_id", request)
	case errors.Is(err, ports.ErrUnavailable) && errors.Is(ctx.Err(), context.Canceled):
		// The caller left before anything was committed. The database is fine.
	case errors.Is(err, ports.ErrSchema):
		s.metrics.Count(telemetry.StorageUnavailable)
		s.log.Error("this binary does not fit the database schema", "error", err.Error(), "request_id", request)
	case errors.Is(err, ports.ErrUnavailable):
		s.metrics.Count(telemetry.StorageUnavailable)
		s.log.Warn("storage unavailable", "request_id", request)
	case errors.Is(err, evidence.ErrKeyMismatch):
		s.metrics.Count(telemetry.StorageUnavailable)
		s.log.Error("the ledger expects another signing key", "request_id", request)
	default:
		// Unexpected errors may describe data, so log only that one happened.
		s.metrics.Count(telemetry.StorageUnavailable)
		s.log.Error("unexpected enforcement failure", "request_id", request)
	}
	return model.ReasonStorageUnavailable
}

// Reject records an authenticated request that failed validation. A lost
// record is counted and does not change the answer.
func (s *Service) Reject(ctx context.Context, caller model.Caller, request uuid.UUID, code string) {
	// A client that disconnects must not be able to suppress the record.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cfg.Deadline)
	defer cancel()
	event := model.Event{
		RequestID: &request, ActorType: model.ActorAgent, ActorID: model.Ptr(caller.AgentID.String()),
		CredentialID: &caller.CredentialID, Kind: model.KindRequestRejected, AgentID: &caller.AgentID,
		SafeSummary: map[string]any{"validation_code": code},
	}
	err := s.store.InTx(ctx, func(ctx context.Context, tx ports.EnforceTx) error { return s.ledger.Append(ctx, tx, event) })
	if err != nil {
		s.metrics.Count(telemetry.RejectionNotLogged)
		s.log.Warn("a rejection could not be recorded", "request_id", request)
	}
}

// Allowed lists the tools of an integration that some request of the caller may
// use directly. It is a view for discovery and says nothing about conditions or
// limits. Each call is decided again.
func (s *Service) Allowed(ctx context.Context, caller model.Caller, integration string, tools []ports.Tool) ([]ports.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.Deadline)
	defer cancel()
	var out []ports.Tool
	err := s.store.InTx(ctx, func(ctx context.Context, tx ports.EnforceTx) error {
		out = nil
		cfg, err := tx.LockConfig(ctx)
		if err != nil {
			return err
		}
		agent, err := tx.Agent(ctx, caller.AgentID)
		if err != nil {
			return err
		}
		target, err := tx.Integration(ctx, integration)
		if err != nil {
			return err
		}
		_, compiled, err := s.active(ctx, tx, cfg)
		if err != nil || !agent.Active {
			return err
		}
		for _, tool := range tools {
			outlook := compiled.Outlook(agent.ID, target.ID, tool.Name, tool.MinimumDecision)
			if outlook.Decision == model.Allow && s.connectors.Enabled(target, tool.Name) {
				out = append(out, tool)
			}
		}
		return nil
	})
	return out, err
}

// callEvent records what an agent's request led to.
func callEvent(c model.Call, kind string, request uuid.UUID) model.Event {
	e := c.Event(kind)
	e.ActorType, e.ActorID = model.ActorAgent, model.Ptr(c.AgentID.String())
	if request != uuid.Nil() {
		e.RequestID = &request
	}
	if c.CredentialID != uuid.Nil() {
		e.CredentialID = &c.CredentialID
	}
	return e
}

func orEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// retryDigest hides the caller's key. The key is a random UUID, so a plain
// digest cannot be reversed.
func retryDigest(agent, key uuid.UUID) []byte {
	h := sha256.New()
	h.Write([]byte("aegis.retry.v1\x00"))
	h.Write(agent[:])
	h.Write(key[:])
	return h.Sum(nil)
}

// fingerprint binds the normalized request to its retry key.
func (s *Service) fingerprint(agent, integration uuid.UUID, tool string, args model.Arguments) ([]byte, error) {
	canonical, err := strict.Canonical(map[string]any{
		"tenant_id": s.cfg.Tenant, "agent_id": agent, "integration_id": integration, "tool": tool, "arguments": args.Fields(),
	})
	if err != nil {
		return nil, err
	}
	h := hmac.New(sha256.New, s.cfg.BindingKey)
	h.Write([]byte("aegis.fingerprint.v1\x00"))
	h.Write(canonical)
	return h.Sum(nil), nil
}
