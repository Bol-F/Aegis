package manage

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"uuid"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/wire"
)

// refused ends a change with a documented status and reason.
type refused struct {
	status int
	reason model.Reason
}

func (r *refused) Error() string { return string(r.reason) }

var errStale = &refused{http.StatusPreconditionFailed, "stale"}

// precondition returns the entity tag of If-Match and answers a missing or
// malformed one itself.
func precondition(w http.ResponseWriter, r *http.Request) (string, bool) {
	value, single := wire.Single(r, "If-Match")
	if single && value == "" {
		wire.Fail(w, http.StatusPreconditionRequired, "precondition_required")
		return "", false
	}
	tag, opened := strings.CutPrefix(value, `"`)
	tag, closed := strings.CutSuffix(tag, `"`)
	if !single || !opened || !closed || tag == "" || strings.Contains(tag, `"`) {
		wire.Fail(w, http.StatusPreconditionFailed, "stale")
		return "", false
	}
	return tag, true
}

// recheck refuses a person whose role or session ended after the request began.
// It runs under the configuration lock, so a removal that committed first wins.
func recheck(ctx context.Context, tx interface {
	Standing(ctx context.Context, person, session uuid.UUID) (active bool, roles []string, err error)
}, p identity.Principal, role string) error {
	active, roles, err := tx.Standing(ctx, p.Person.ID, p.SessionID)
	if err == nil && (!active || !slices.Contains(roles, role)) {
		err = &refused{http.StatusForbidden, model.ReasonForbidden}
	}
	return err
}

// change runs one configuration change of an operator under the exclusive lock.
func (s *Server) change(ctx context.Context, p identity.Principal, fn func(context.Context, ports.ConfigTx, model.Config) error) error {
	return s.config.InConfigTx(ctx, func(ctx context.Context, tx ports.ConfigTx) error {
		cfg, err := tx.LockConfig(ctx)
		if err != nil {
			return err
		}
		if err := recheck(ctx, tx, p, Operator); err != nil {
			return err
		}
		return fn(ctx, tx, cfg)
	})
}

// record appends the evidence of a change made by a signed-in person.
func (s *Server) record(ctx context.Context, tx ports.LedgerTx, p identity.Principal, e model.Event) error {
	request := wire.RequestID(ctx)
	e.RequestID, e.ActorType, e.ActorID = &request, model.ActorPerson, model.Ptr(p.Person.ID.String())
	return s.ledger.Append(ctx, tx, e)
}

// answerError maps a failed change.
func (s *Server) answerError(w http.ResponseWriter, r *http.Request, err error) {
	if v, ok := errors.AsType[*refused](err); ok {
		wire.Fail(w, v.status, v.reason)
		return
	}
	s.fail(w, r, err)
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		wire.Fail(w, http.StatusNotFound, model.ReasonNotFound)
		return id, false
	}
	return id, true
}
