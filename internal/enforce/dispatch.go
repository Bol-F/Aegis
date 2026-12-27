package enforce

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/review"
	"github.com/Bol-F/Aegis/internal/telemetry"
)

const (
	// sendBefore is the oldest reservation that may still be sent. A process
	// that stalled longer must not act on a call that recovery may have closed.
	sendBefore = 10 * time.Second
	// staleAfter is the age at which a reservation without an outcome is
	// closed. It exceeds sendBefore plus the target timeout and the retries.
	staleAfter = 30 * time.Second
	// SweepInterval is the pause between recovery passes.
	SweepInterval = 5 * time.Second
	sweepBatch    = 100
	// reviewBatch covers every open review of 200 agents. One that lost its basis
	// can have the latest deadline of all.
	reviewBatch = review.MaxPerAgent * 200

	completionAttempts = 3
	completionPause    = 150 * time.Millisecond
	// completionTimeout is longer than admission because an unrecorded outcome
	// costs more than a slow answer.
	completionTimeout = 2 * time.Second
)

// permit is one reserved dispatch. Only the request that committed the
// reservation holds it.
type permit struct {
	call       model.Call
	connector  ports.Connector
	invocation ports.Invocation
	release    func()
}

// dispatchable refuses a request that could not be sent at the moment. It runs
// before anything is stored, also before a review that could not be used.
func (s *Service) dispatchable(cfg model.Config, integration ports.Integration, tool ports.Tool) error {
	if reason := s.closed(cfg.Assurance); reason != "" {
		return &closedError{reason}
	}
	if !s.connectors.Enabled(integration, tool.Name) {
		return errPermit
	}
	return nil
}

// closed returns why nothing may be dispatched, or an empty reason. The log gets
// one line whenever that changes, and one after each start.
func (s *Service) closed(a model.Assurance) model.Reason {
	reason := s.cfg.Gate.Closed(a)
	if !s.door.turned(a, reason) {
		return reason
	}
	switch reason {
	case "":
		s.log.Info("dispatch is open")
	case model.ReasonDispatchFrozen:
		s.log.Error("dispatch is closed", "reason", reason)
	default:
		s.log.Warn("dispatch is closed", "reason", reason)
	}
	return reason
}

// look notices that dispatch opened or closed while nobody asked for anything.
func (s *Service) look(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()
	return s.store.InTx(ctx, func(ctx context.Context, tx ports.EnforceTx) error {
		cfg, err := tx.LockConfig(ctx)
		if err == nil {
			s.closed(cfg.Assurance)
		}
		return err
	})
}

// prepare finds the connector and takes a dispatch slot before anything is
// stored, so an unusable permit leaves no trace of a dispatch.
func (s *Service) prepare(agent uuid.UUID, cfg model.Config, integration ports.Integration, tool ports.Tool) (*permit, error) {
	if err := s.dispatchable(cfg, integration, tool); err != nil {
		return nil, err
	}
	connector, err := s.connectors.For(integration)
	if err != nil {
		return nil, errPermit
	}
	release, ok := s.slots.take(agent)
	if !ok {
		return nil, fmt.Errorf("%w: dispatch limit reached", ports.ErrBusy)
	}
	return &permit{connector: connector, release: release}, nil
}

func (p *permit) bind(tenant uuid.UUID, call model.Call, args model.Arguments) {
	p.call = call
	p.invocation = ports.Invocation{OperationID: call.ID, Action: model.Action{
		TenantID: tenant, AgentID: call.AgentID, IntegrationID: call.IntegrationID, IntegrationSlug: call.IntegrationSlug,
		IntegrationRevision: call.IntegrationRevision, Tool: call.Tool, Effect: call.Effect, Args: args,
	}}
}

// dispatch contacts the target once and records what is known afterwards.
func (s *Service) dispatch(ctx context.Context, reserved time.Time, p *permit) Result {
	outcome := ports.Outcome{Status: ports.OutcomeFailed, Reason: model.ReasonDispatchExpired}
	begin := time.Now()
	if begin.Sub(reserved) <= sendBefore {
		outcome = p.connector.Invoke(ctx, p.invocation)
	} else {
		s.metrics.Count(telemetry.DispatchRefused)
	}
	waited := time.Since(begin)
	out := s.complete(ctx, p.call, outcome)
	out.Target = waited
	return out
}

// settle maps an outcome to the state that records it.
func settle(effect model.Effect, o ports.Outcome) (model.CallState, string, model.Reason) {
	switch {
	case o.Status == ports.OutcomeSucceeded:
		return model.StateSucceeded, model.KindCallSucceeded, model.ReasonCompleted
	case o.Status == ports.OutcomeFailed:
		return model.StateFailed, model.KindCallFailed, o.Reason
	case effect == model.Read:
		// A read has no effect, so an unclear answer is a failed one.
		return model.StateFailed, model.KindCallFailed, model.ReasonTargetInvalid
	default:
		return model.StateUnknown, model.KindCallUnknown, model.ReasonOutcomeUnknown
	}
}

// complete stores the outcome before any target data is returned.
func (s *Service) complete(ctx context.Context, call model.Call, outcome ports.Outcome) Result {
	state, kind, reason := settle(call.Effect, outcome)
	next := call
	next.State, next.Reason = state, reason
	if outcome.ReceiptRef != "" && state == model.StateSucceeded {
		next.ReceiptRef = &outcome.ReceiptRef
	}
	// ours is whether the call may have got this outcome from here.
	ours := false
	for attempt := range completionAttempts {
		if attempt > 0 {
			time.Sleep(completionPause)
		}
		moved, err := s.move(ctx, call.State, next, kind)
		ours = ours || moved || errors.Is(err, ports.ErrCommitUncertain)
		if err == nil && !moved {
			// Either an earlier attempt did commit, or recovery closed the call.
			var stored model.Call
			if stored, err = s.store.CallForAgent(ctx, call.AgentID, call.ID); err == nil {
				if stored.State != state || stored.Reason != reason {
					return Result{Call: &stored}
				}
				moved = true
			}
		}
		if moved {
			if state == model.StateUnknown && ours {
				s.unknown(next)
			}
			out := Result{Call: &next}
			if state == model.StateSucceeded {
				out.Output = outcome.Result
			}
			return out
		}
	}
	// The outcome is known here but not recorded, so it must be withheld. The
	// sweep closes the call.
	s.metrics.Count(telemetry.CompletionUnwritten)
	s.log.Error("an outcome could not be recorded", "call_id", call.ID)
	if state == model.StateUnknown && ours {
		s.doubt(next)
	}
	call.Reason = model.ReasonStorageUnavailable
	if call.Effect == model.Write {
		call.Reason = model.ReasonOutcomeUnknown
	}
	return Result{Call: &call}
}

// move changes the state and appends the matching event in one transaction.
// It returns false if the call was no longer in the expected state.
func (s *Service) move(ctx context.Context, from model.CallState, next model.Call, kind string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()
	moved := false
	err := s.store.InTx(ctx, func(ctx context.Context, tx ports.EnforceTx) error {
		var err error
		if moved, err = tx.Transition(ctx, next.ID, from, next.State, next.Reason, next.ReceiptRef); err != nil || !moved {
			return err
		}
		return s.ledger.Append(ctx, tx, outcomeEvent(next, kind))
	})
	return moved && err == nil, err
}

// outcomeEvent records how a call went on after its reservation.
func outcomeEvent(next model.Call, kind string) model.Event {
	e := callEvent(next, kind, next.RequestID)
	e.ReceiptRef = next.ReceiptRef
	if next.RequestID == uuid.Nil() {
		// Recovery acts for the system, not for the agent.
		e.ActorType, e.ActorID, e.CredentialID = model.ActorSystem, nil, nil
	}
	return e
}

// unsent is a reservation that this process never sent and could not withdraw.
type unsent struct {
	call  model.Call
	since time.Time
}

// withdraw ends a reservation whose commit was not confirmed. Nothing was sent
// for it. If that fails, the next recovery pass tries again.
func (s *Service) withdraw(ctx context.Context, call model.Call) {
	if ended, err := s.unreserve(ctx, call); err != nil || !ended {
		// Whoever closes this reservation by its age does not know it.
		s.log.Warn("a reservation was never sent and waits for its withdrawal", "call_id", call.ID, "dispatched_at", call.DispatchedAt.UTC())
		call.RequestID = uuid.Nil()
		s.remember(unsent{call, time.Now()})
	}
}

func (s *Service) remember(open ...unsent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unsent = append(s.unsent, open...)
}

// neverSent reports whether this very reservation still waits for its
// withdrawal.
func (s *Service) neverSent(call model.Call) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.unsent, func(u unsent) bool {
		return u.call.ID == call.ID && u.call.DispatchedAt.Equal(*call.DispatchedAt)
	})
}

// unreserve ends exactly this reservation. An equal request may have made
// another one since and sent it.
func (s *Service) unreserve(ctx context.Context, call model.Call) (ended bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()
	next := call
	next.State, next.Reason = model.StateFailed, model.ReasonDispatchExpired
	err = s.store.InTx(ctx, func(ctx context.Context, tx ports.EnforceTx) error {
		var err error
		if ended, err = tx.Withdraw(ctx, call.ID, *call.DispatchedAt, next.Reason); err != nil || !ended {
			return err
		}
		return s.ledger.Append(ctx, tx, outcomeEvent(next, model.KindCallFailed))
	})
	return ended && err == nil, err
}

// sweepUnsent tries the remembered withdrawals again. It stops at the first
// failure, so that an outage costs one timeout per pass, and starts with
// another call next time. The reservation of an allowed read is invisible until
// its transaction ends, so one that is not there is looked for again until the
// ordinary sweep would close it.
func (s *Service) sweepUnsent(ctx context.Context) error {
	s.mu.Lock()
	open := s.unsent
	s.unsent = nil
	s.mu.Unlock()
	for i, u := range open {
		ended, err := s.unreserve(ctx, u.call)
		if err != nil {
			s.remember(append(open[i+1:], u)...)
			return err
		}
		if !ended && time.Since(u.since) < staleAfter {
			s.remember(u)
		}
	}
	return nil
}

// Run closes abandoned reservations until ctx ends.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(SweepInterval)
	defer tick.Stop()
	for {
		if err := errors.Join(s.look(ctx), s.Sweep(ctx, staleAfter), s.SweepReviews(ctx)); err != nil && ctx.Err() == nil {
			s.metrics.Count(telemetry.SweepFailed)
			s.log.Warn("recovery pass failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Sweep ends every reservation older than age that has no recorded outcome. It
// never sends anything. One that waits for its withdrawal is left to the next
// pass, because its outcome is known.
func (s *Service) Sweep(ctx context.Context, age time.Duration) error {
	failed := errors.Join(s.sweepDoubtful(ctx), s.sweepUnsent(ctx))
	listCtx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()
	stale, err := s.store.StaleDispatches(listCtx, age, sweepBatch)
	if err != nil {
		return errors.Join(failed, err)
	}
	for _, call := range stale {
		if s.neverSent(call) {
			continue
		}
		next, kind := call, model.KindCallAbandoned
		next.RequestID = uuid.Nil()
		next.State, next.Reason = model.StateAbandoned, model.ReasonInterrupted
		if call.Effect == model.Write {
			next.State, next.Reason, kind = model.StateUnknown, model.ReasonOutcomeUnknown, model.KindCallUnknown
		}
		moved, err := s.move(ctx, call.State, next, kind)
		switch {
		case next.State != model.StateUnknown:
		case moved:
			s.unknown(next)
		case errors.Is(err, ports.ErrCommitUncertain):
			s.doubt(next)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

// unknown tells the operator that a person has to find out what a write did.
func (s *Service) unknown(call model.Call) {
	s.metrics.Count(telemetry.OutcomeUnknown)
	s.log.Warn("the outcome of a write is unknown", "call_id", call.ID, "integration", call.IntegrationSlug, "tool", call.Tool)
}

func (s *Service) doubt(calls ...model.Call) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.doubtful = append(s.doubtful, calls...)
}

// sweepDoubtful looks up what the commits did that nobody confirmed.
func (s *Service) sweepDoubtful(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, completionTimeout)
	defer cancel()
	s.mu.Lock()
	open := s.doubtful
	s.doubtful = nil
	s.mu.Unlock()
	for i, call := range open {
		stored, err := s.store.CallForAgent(ctx, call.AgentID, call.ID)
		if errors.Is(err, ports.ErrNotFound) {
			continue // The database was replaced by a copy without this call.
		}
		if err != nil {
			s.doubt(open[i:]...)
			return err
		}
		// A reservation that is still open belongs to this pass. An operator may
		// have settled the write already, and it was unknown before.
		if stored.State != call.State && stored.State != model.StateReconciled {
			continue
		}
		s.unknown(call)
	}
	return nil
}

// Status returns one call to the agent that made it.
func (s *Service) Status(ctx context.Context, caller model.Caller, id uuid.UUID) (model.Call, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.Deadline)
	defer cancel()
	call, err := s.store.CallForAgent(ctx, caller.AgentID, id)
	return call.Effective(), err
}
