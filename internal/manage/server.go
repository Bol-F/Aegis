// Package manage serves the browser and operators. It can read and change
// configuration but has no path to a tool connector.
package manage

import (
	"context"
	"crypto/subtle"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"golang.org/x/time/rate"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/telemetry"
	"github.com/Bol-F/Aegis/internal/wire"
)

// Roles.
const (
	Analyst   = "analyst"
	Developer = "developer"
	Reviewer  = "reviewer"
	Operator  = "operator"
)

const bodyLimit = 64 << 10

// Config holds the fixed parts of a Server.
type Config struct {
	// Demo enables the local reader token and marks the UI.
	Demo bool
	// Secure requires HTTPS cookies. Only the HTTP loopback demo turns it off.
	Secure  bool
	Origins []string
	// Deadline bounds each storage operation.
	Deadline time.Duration
}

// Server is the management API.
type Server struct {
	cfg      Config
	sessions *identity.Sessions
	evidence ports.Investigation
	ready    func(context.Context) error
	assets   fs.FS
	metrics  *telemetry.Metrics
	log      *slog.Logger
	signIns  *rate.Limiter
	tenant   string
	started  time.Time
}

// New returns a Server. tenant is the display label.
func New(cfg Config, tenant string, sessions *identity.Sessions, evidence ports.Investigation, ready func(context.Context) error, assets fs.FS, metrics *telemetry.Metrics, log *slog.Logger) *Server {
	return &Server{cfg: cfg, tenant: tenant, sessions: sessions, evidence: evidence, ready: ready, assets: assets,
		metrics: metrics, log: log, signIns: rate.NewLimiter(1, 10), started: time.Now().UTC()}
}

// Routes returns the complete handler without the shared Guard.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("GET /api/v1/session", s.methods)
	mux.HandleFunc("POST /api/v1/session", s.signIn)
	mux.HandleFunc("DELETE /api/v1/session", s.signedIn(s.signOut))
	mux.HandleFunc("GET /api/v1/me", s.signedIn(s.me))
	mux.HandleFunc("GET /api/v1/events", s.signedIn(s.events, Analyst, Operator, Developer))
	mux.HandleFunc("GET /api/v1/calls/{call_id}", s.signedIn(s.call, Analyst, Operator, Developer))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { wire.Fail(w, http.StatusNotFound, model.ReasonNotFound) })
	mux.Handle("/", s.ui())
	return s.origin(mux)
}

func (s *Server) features() []string { return []string{"events"} }

// origin refuses requests that a foreign page could have started.
func (s *Server) origin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin, ok := wire.Single(r, "Origin")
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead
		if !ok || (origin != "" && !slices.Contains(s.cfg.Origins, origin)) || (origin == "" && !safe) {
			wire.Fail(w, http.StatusForbidden, model.ReasonInvalidOrigin)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type handler func(w http.ResponseWriter, r *http.Request, p identity.Principal)

// signedIn requires a session, one of the roles if any are given, and a CSRF
// token for changes.
func (s *Server) signedIn(next handler, roles ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Deadline)
		defer cancel()
		r = r.WithContext(ctx)
		p, err := s.sessions.Authenticate(ctx, s.cookie(r))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if r.Method != http.MethodGet {
			token, ok := wire.Single(r, "X-CSRF-Token")
			if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(p.CSRF)) != 1 {
				wire.Fail(w, http.StatusForbidden, "csrf_required")
				return
			}
		}
		if len(roles) > 0 && !p.Has(roles...) {
			wire.Fail(w, http.StatusForbidden, model.ReasonForbidden)
			return
		}
		next(w, r, p)
	}
}

// fail maps storage and identity errors to safe answers.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		wire.Fail(w, http.StatusUnauthorized, model.ReasonUnauthenticated)
	case errors.Is(err, ports.ErrNotFound):
		wire.Fail(w, http.StatusNotFound, model.ReasonNotFound)
	case errors.Is(err, ports.ErrBusy):
		s.metrics.Count(telemetry.Overloaded)
		wire.Fail(w, http.StatusServiceUnavailable, model.ReasonOverloaded)
	default:
		s.metrics.Count(telemetry.StorageUnavailable)
		s.log.Warn("management storage failure", "request_id", wire.RequestID(r.Context()))
		wire.Fail(w, http.StatusServiceUnavailable, model.ReasonStorageUnavailable)
	}
}

func (s *Server) cookieName() string {
	if s.cfg.Secure {
		return "__Host-aegis_session"
	}
	return "aegis_session"
}

func (s *Server) cookie(r *http.Request) string {
	if c := r.CookiesNamed(s.cookieName()); len(c) == 1 {
		return c[0].Value
	}
	return ""
}

func (s *Server) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: s.cfg.Secure, SameSite: http.SameSiteLaxMode})
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.ready(ctx); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}
