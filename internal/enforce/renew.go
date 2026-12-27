package enforce

import (
	"context"
	"errors"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

var errTooSoon = errors.New("renewed too soon")

// RenewalPause is how long an agent waits between two tokens. The database
// demands it.
const RenewalPause = time.Minute

// Renewal is a new token of an agent.
type Renewal struct {
	Token string
	// ExpiresAt is the end of this token, Until the end of every later one.
	ExpiresAt, Until time.Time
}

// Renew replaces the caller's token by one for the same agent, owner and epoch.
// It gives no more access than before, and none for longer than an operator
// allowed. Open reviews go on. An empty reason means that it worked.
func (s *Service) Renew(ctx context.Context, caller model.Caller, request uuid.UUID) (Renewal, model.Reason) {
	txCtx, cancel := context.WithTimeout(ctx, s.cfg.Deadline)
	defer cancel()
	id, token := uuid.New(), identity.NewToken(identity.AgentPrefix)
	out := Renewal{Token: token.Raw}
	err := s.store.InTx(txCtx, func(ctx context.Context, tx ports.EnforceTx) error {
		if _, err := tx.LockConfig(ctx); err != nil {
			return err
		}
		agent, err := tx.Agent(ctx, caller.AgentID)
		if err != nil {
			return err
		}
		usable, err := tx.CredentialUsable(ctx, caller.CredentialID, caller.AgentID)
		if err != nil {
			return err
		}
		switch {
		case !usable || agent.Epoch != caller.Epoch:
			return errUnauthenticated
		case !agent.Active:
			return refuse(model.ReasonAgentInactive)
		}
		out.ExpiresAt, out.Until, err = tx.RenewCredential(ctx, caller.CredentialID, id, token.KeyID, token.Digest)
		if errors.Is(err, ports.ErrTooSoon) {
			return errTooSoon
		}
		if errors.Is(err, ports.ErrNotFound) {
			return refuse(model.ReasonNotRenewable)
		}
		if err != nil {
			return err
		}
		return s.ledger.Append(ctx, tx, model.Event{RequestID: &request, ActorType: model.ActorAgent, ActorID: model.Ptr(caller.AgentID.String()),
			CredentialID: &caller.CredentialID, Kind: model.KindAgentRenewed, AgentID: &caller.AgentID,
			SafeSummary: map[string]any{"epoch": agent.Epoch, "key_id": token.KeyID, "expires_at": out.ExpiresAt.UTC().Format(model.TimeFormat),
				"renewable_until": out.Until.UTC().Format(model.TimeFormat)}})
	})
	if err == nil {
		return out, ""
	}
	if errors.Is(err, errTooSoon) {
		// An agent that repeats this in a loop must not fill the ledger with it.
		return Renewal{}, model.ReasonRateLimited
	}
	return Renewal{}, s.fail(ctx, caller, Request{RequestID: request}, err).Reason
}
