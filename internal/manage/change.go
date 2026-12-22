package manage

import (
	"context"
	"errors"
	"net/http"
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

// change runs one configuration change under the exclusive lock.
func (s *Server) change(ctx context.Context, fn func(context.Context, ports.ConfigTx, model.Config) error) error {
	return s.config.InConfigTx(ctx, func(ctx context.Context, tx ports.ConfigTx) error {
		cfg, err := tx.LockConfig(ctx)
		if err != nil {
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
