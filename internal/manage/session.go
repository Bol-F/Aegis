package manage

import (
	"context"
	"errors"
	"net/http"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/strict"
	"github.com/Bol-F/Aegis/internal/telemetry"
	"github.com/Bol-F/Aegis/internal/wire"
)

type meBody struct {
	PersonID    string   `json:"person_id"`
	DisplayName string   `json:"display_name"`
	Tenant      string   `json:"tenant"`
	Roles       []string `json:"roles"`
	Demo        bool     `json:"demo"`
	Features    []string `json:"features"`
	CSRFToken   string   `json:"csrf_token"`
	ExpiresAt   string   `json:"session_expires_at"`
}

func (s *Server) profile(p identity.Principal) meBody {
	return meBody{PersonID: p.Person.ID.String(), DisplayName: p.Person.DisplayName, Tenant: s.cfg.Tenant, Roles: p.Person.Roles,
		Demo: s.cfg.Demo, Features: s.features(), CSRFToken: p.CSRF, ExpiresAt: p.ExpiresAt.UTC().Format(model.TimeFormat)}
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, p identity.Principal) {
	wire.JSON(w, http.StatusOK, s.profile(p))
}

func (s *Server) methods(w http.ResponseWriter, _ *http.Request) {
	methods := []string{}
	if s.cfg.Demo {
		methods = append(methods, "reader_token")
	}
	if s.provider != nil {
		methods = append(methods, "oidc")
	}
	wire.JSON(w, http.StatusOK, map[string]any{"methods": methods, "demo": s.cfg.Demo})
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Demo {
		wire.Fail(w, http.StatusNotFound, model.ReasonNotFound)
		return
	}
	if !s.signIns.Allow() {
		s.metrics.Count(telemetry.RateLimited)
		w.Header().Set("Retry-After", "1")
		wire.Fail(w, http.StatusTooManyRequests, model.ReasonRateLimited)
		return
	}
	var in struct {
		ReaderToken *string `json:"reader_token"`
	}
	if !readInto(w, r, &in) {
		return
	}
	if in.ReaderToken == nil {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Deadline)
	defer cancel()
	cookie, p, err := s.sessions.SignInWithReaderToken(ctx, wire.RequestID(ctx), *in.ReaderToken)
	if err != nil {
		if errors.Is(err, identity.ErrUnauthenticated) {
			s.metrics.Count(telemetry.SignInFailed)
		}
		s.fail(w, r, err)
		return
	}
	s.setCookie(w, cookie, int(identity.SessionLifetime.Seconds()))
	wire.JSON(w, http.StatusOK, s.profile(p))
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if err := s.sessions.SignOut(r.Context(), wire.RequestID(r.Context()), p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.setCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

// readInto strictly decodes a request body and answers failures itself.
func readInto(w http.ResponseWriter, r *http.Request, v any) bool {
	return readUpTo(bodyLimit, w, r, v)
}

func readUpTo(limit int64, w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := wire.ReadJSON(w, r, limit)
	switch {
	case errors.Is(err, wire.ErrTooLarge):
		wire.Fail(w, http.StatusRequestEntityTooLarge, model.ReasonBodyTooLarge)
		return false
	case errors.Is(err, wire.ErrMediaType):
		wire.Fail(w, http.StatusUnsupportedMediaType, model.ReasonUnsupportedMedia)
		return false
	case err != nil:
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return false
	}
	if err := strict.Decode(body, v); err != nil {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return false
	}
	return true
}
