package manage

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/telemetry"
	"github.com/Bol-F/Aegis/internal/wire"
)

// providerDeadline bounds one sign-in step at the provider.
const providerDeadline = 5 * time.Second

// Provider is the configured identity provider.
type Provider interface {
	Begin(ctx context.Context) (redirect, browser string, err error)
	Finish(ctx context.Context, query url.Values, browser string) (identity.Subject, error)
}

func (s *Server) attemptCookie() string {
	if s.cfg.Secure {
		return "__Host-aegis_login"
	}
	return "aegis_login"
}

func (s *Server) setAttempt(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.attemptCookie(), Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: s.cfg.Secure, SameSite: http.SameSiteLaxMode})
}

// back returns to the sign-in page with a fixed code.
func (s *Server) back(w http.ResponseWriter, r *http.Request, code string) {
	s.metrics.Count(telemetry.SignInFailed)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/?signin_error="+code, http.StatusFound)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), providerDeadline)
	defer cancel()
	redirect, browser, err := s.provider.Begin(ctx)
	if err != nil {
		s.back(w, r, "provider_unavailable")
		return
	}
	s.setAttempt(w, browser, 600)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, redirect, http.StatusFound)
}

func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	browser := ""
	if c := r.CookiesNamed(s.attemptCookie()); len(c) == 1 {
		browser = c[0].Value
	}
	s.setAttempt(w, "", -1)
	provider, done := context.WithTimeout(r.Context(), providerDeadline)
	defer done()
	subject, err := s.provider.Finish(provider, r.URL.Query(), browser)
	switch {
	case errors.Is(err, identity.ErrState):
		s.back(w, r, "invalid_state")
		return
	case errors.Is(err, identity.ErrAccessDenied):
		s.back(w, r, "access_denied")
		return
	case err != nil:
		s.back(w, r, "provider_unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Deadline)
	defer cancel()
	// Signing in again must not leave the earlier session usable.
	if old, err := s.sessions.Authenticate(ctx, s.cookie(r), true); err == nil {
		if err := s.sessions.Close(ctx, wire.RequestID(ctx), old); err != nil {
			s.report(r, err)
			s.back(w, r, "unavailable")
			return
		}
	}
	cookie, _, err := s.sessions.SignInWithProvider(ctx, wire.RequestID(ctx), subject)
	switch {
	case errors.Is(err, identity.ErrNotProvisioned):
		s.back(w, r, "no_membership")
	case errors.Is(err, identity.ErrMFARequired):
		s.back(w, r, "mfa_required")
	case err != nil:
		s.report(r, err)
		s.back(w, r, "unavailable")
	default:
		s.setCookie(w, cookie, int(identity.SessionLifetime.Seconds()))
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/", http.StatusFound)
	}
}
