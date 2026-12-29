package enforce

import (
	"context"
	"errors"
	"maps"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/review"
)

// admitted is a request whose identity and configuration were checked in the
// current transaction.
type admitted struct {
	cfg         model.Config
	caller      model.Caller
	agent       ports.Agent
	integration ports.Integration
	req         Request
}

// room refuses a review that nobody could use or that would flood reviewers.
func (s *Service) room(ctx context.Context, tx ports.EnforceTx, integration uuid.UUID, resource string, agent uuid.UUID) error {
	work, err := tx.OpenWork(ctx, integration, resource, agent)
	if err != nil {
		return err
	}
	if work.Write {
		return refuse(model.ReasonWriteUnresolved)
	}
	if work.Review != nil {
		open, err := s.settleReview(ctx, tx, *work.Review)
		if err != nil {
			return err
		}
		if open {
			return refuse(model.ReasonReviewPending)
		}
	}
	if work.Reviews >= review.MaxPerAgent {
		return refuse(model.ReasonTooManyPending)
	}
	return nil
}

func (s *Service) binding(call model.Call, agent ports.Agent, integration ports.Integration, policyRevision int, args model.Arguments) review.Binding {
	return review.Binding{
		TenantID: s.cfg.Tenant, CallID: call.ID, AgentID: agent.ID, OwnerID: agent.OwnerID, CredentialEpoch: agent.Epoch,
		IntegrationID: integration.ID, IntegrationRevision: integration.Revision, CatalogDigest: integration.CatalogDigest,
		Connector: integration.Connector, TargetRef: integration.TargetRef,
		ReadCredentialRef: integration.ReadCredential, WriteCredentialRef: integration.WriteCredential,
		Tool: call.Tool, PolicyRevision: policyRevision, Arguments: args.Fields(),
	}
}

// request opens the review of a pending call.
func (s *Service) request(ctx context.Context, tx ports.EnforceTx, call model.Call, agent ports.Agent, integration ports.Integration, args model.Arguments) (model.Call, error) {
	seal, err := s.binding(call, agent, integration, call.PolicyRevision, args).Seal(s.cfg.BindingKey)
	if err != nil {
		return call, err
	}
	id := uuid.New()
	expires, err := tx.InsertReview(ctx, id, call.ID, agent.OwnerID, seal, s.cfg.Review.Decide, s.cfg.Review.Use)
	if err == nil && s.cfg.Notify {
		err = tx.InsertNotice(ctx, id)
	}
	call.ApprovalID, call.ApprovalExpiresAt = &id, &expires
	return call, err
}

// resume uses a granted review exactly once. Everything the grant relied on is
// checked again under the locks that the reservation holds.
func (s *Service) resume(ctx context.Context, tx ports.EnforceTx, in admitted, id uuid.UUID) (out admission, err error) {
	call, r, err := tx.LockReview(ctx, id)
	if errors.Is(err, ports.ErrNotFound) || (err == nil && r.ID != in.req.ApprovalID) {
		return out, refuse(model.ReasonApprovalMismatch)
	}
	if err != nil {
		return out, err
	}
	answer := func(c model.Call, replayed bool) admission {
		return admission{Result: Result{Call: &c, Replayed: replayed}}
	}
	if r.State != model.ApprovalPending && r.State != model.ApprovalApproved {
		return answer(call, true), nil
	}
	reason, cause, err := s.usable(ctx, tx, in, call, r)
	if err != nil {
		return out, err
	}
	if cause != "" {
		closed, err := s.lapse(ctx, tx, call, r, cause)
		return answer(closed, false), err
	}
	if r.State == model.ApprovalPending {
		return answer(call, true), nil
	}

	ready, err := s.prepare(in.agent.ID, in.cfg, in.integration, in.req.Tool)
	if err != nil {
		return out, err
	}
	defer func() {
		if out.permit == nil {
			ready.release()
		}
	}()
	used, err := tx.EndReview(ctx, r, model.ApprovalConsumed)
	if err != nil || !used {
		return out, errors.Join(err, notMoved(used))
	}
	next := call
	next.State, next.Decision, next.Reason = model.StateDispatching, model.Allow, reason
	next.RequestID, next.CredentialID = in.req.RequestID, in.caller.CredentialID
	next.DispatchedAt, err = tx.Reserve(ctx, call.ID, next.Reason)
	if errors.Is(err, ports.ErrWriteOpen) {
		return out, refuse(model.ReasonWriteUnresolved)
	}
	if err != nil || next.DispatchedAt == nil {
		return out, errors.Join(err, notMoved(next.DispatchedAt != nil))
	}
	for _, kind := range []string{model.KindApprovalConsumed, model.KindCallPermitted} {
		if err := s.ledger.Append(ctx, tx, callEvent(next, kind, in.req.RequestID)); err != nil {
			return out, err
		}
	}
	ready.bind(s.cfg.Tenant, next, in.req.Args)
	out.Call, out.permit = &next, ready
	return out, nil
}

// notMoved reports a locked row that did not change as expected.
func notMoved(moved bool) error {
	if moved {
		return nil
	}
	return errors.New("a locked review did not change")
}

// usable rechecks an open review against the present configuration. It returns
// the reason code of the rule that still asks for the review.
func (s *Service) usable(ctx context.Context, tx ports.EnforceTx, in admitted, call model.Call, r ports.Review) (model.Reason, review.Cause, error) {
	if cause := review.Lapse(r); cause != "" {
		return "", cause, nil
	}
	// A closed gate answers for itself and changes nothing.
	if open := s.cfg.Gate.Closed(in.cfg.Assurance) == ""; open && r.VotedAt != nil && !r.VotedAt.After(s.cfg.Gate.Since()) {
		return "", review.Unconfirmed, nil
	}
	same, err := s.binding(call, in.agent, in.integration, in.cfg.ActiveRevision, in.req.Args).Matches(s.cfg.BindingKey, r.Binding)
	if err != nil {
		return "", "", err
	}
	if !same {
		return "", review.BindingChanged, nil
	}
	_, verdict, err := s.evaluate(ctx, tx, in, counted)
	if err != nil {
		return "", "", err
	}
	if verdict.Decision != model.RequireApproval {
		return "", review.PolicyChanged, nil
	}
	if s.excluded(in.integration, in.req) {
		return "", review.ResourceNotListed, nil
	}
	if r.ReviewerID != nil {
		active, roles, err := tx.Standing(ctx, *r.ReviewerID)
		if err != nil {
			return "", "", err
		}
		if review.Ineligible(review.Voter{ID: *r.ReviewerID, Active: active, Roles: roles}, r) != "" {
			return "", review.ReviewerChanged, nil
		}
	}
	return verdict.Reason, "", nil
}

// lapse closes a locked, open review that can no longer be used.
func (s *Service) lapse(ctx context.Context, tx ports.EnforceTx, call model.Call, r ports.Review, cause review.Cause) (model.Call, error) {
	end := cause.End()
	ended, err := tx.EndReview(ctx, r, end.Approval)
	if err != nil || !ended {
		return call, errors.Join(err, notMoved(ended))
	}
	moved, err := tx.Transition(ctx, call.ID, call.State, end.Call, end.Reason, nil)
	if err != nil || !moved {
		return call, errors.Join(err, notMoved(moved))
	}
	call.State, call.Reason, call.Overdue = end.Call, end.Reason, false
	e := call.Event(end.Kind)
	e.ActorType = model.ActorSystem
	e.SafeSummary = maps.Clone(call.Summary)
	e.SafeSummary[model.SummaryCause] = string(cause)
	return call, s.ledger.Append(ctx, tx, e)
}

// settleReview closes the review of a call if it has lapsed. It returns
// whether the review is still open.
func (s *Service) settleReview(ctx context.Context, tx ports.EnforceTx, id uuid.UUID) (open bool, err error) {
	call, r, err := tx.LockReview(ctx, id)
	if err != nil || (r.State != model.ApprovalPending && r.State != model.ApprovalApproved) {
		return false, err
	}
	cause := review.Lapse(r)
	if cause == "" {
		return true, nil
	}
	_, err = s.lapse(ctx, tx, call, r, cause)
	return false, err
}

// SweepReviews closes reviews that are overdue or lost their basis. Votes and
// resumes check the same conditions, so a late sweep extends nothing.
func (s *Service) SweepReviews(ctx context.Context) error {
	listCtx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()
	open, err := s.store.OpenReviews(listCtx, reviewBatch)
	if err != nil {
		return err
	}
	var failed error
	for _, r := range open {
		if review.Lapse(r) == "" {
			continue
		}
		failed = errors.Join(failed, s.closeReview(ctx, r.CallID))
	}
	return failed
}

func (s *Service) closeReview(ctx context.Context, call uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()
	return s.store.InTx(ctx, func(ctx context.Context, tx ports.EnforceTx) error {
		if _, err := tx.LockConfig(ctx); err != nil {
			return err
		}
		_, err := s.settleReview(ctx, tx, call)
		return err
	})
}
