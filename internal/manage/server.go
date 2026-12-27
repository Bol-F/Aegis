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
	"uuid"

	"golang.org/x/time/rate"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/policy"
	"github.com/Bol-F/Aegis/internal/policy/rules"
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

const (
	bodyLimit = 64 << 10
	// policyLimit leaves room for an indented document of policy.MaxBytes.
	policyLimit = 4 * policy.MaxBytes
)

// Config holds the fixed parts of a Server.
type Config struct {
	// Demo enables the local reader token and marks the UI.
	Demo bool
	// Secure requires HTTPS cookies. Only the HTTP loopback demo turns it off.
	Secure  bool
	Origins []string
	// Deadline bounds each storage operation.
	Deadline time.Duration
	// Tenant is the display label and TenantID the ledger identity.
	Tenant   string
	TenantID uuid.UUID
	// MCP describes the MCP endpoint of MCPIntegration if it is enabled.
	MCP            *MCPInfo
	MCPIntegration string
	// Gate is nil if independent checkpoints are not required.
	Gate *evidence.Gate
	// Verifier is the certificate name that may use the evidence listener.
	Verifier string
	// Space is how many bytes the database may take, or zero if nobody said it.
	Space int64
}

// Store is the storage behind the management API.
type Store interface {
	ports.Investigation
	ports.Inventory
	ports.ConfigStore
	ports.ReviewStore
}

// Deps are the collaborators of a Server. None of them can reach a connector.
type Deps struct {
	Sessions *identity.Sessions
	// Provider is nil if no identity provider is configured.
	Provider Provider
	Store    Store
	Ledger   identity.Appender
	// AuditKeys check stored events before they are shown as verified.
	AuditKeys evidence.Keyring
	Catalog   ports.Catalog
	Registry  *rules.Registry
	// Status reports connector configuration without exposing the connector.
	Status func(ports.Integration) ports.ConnectorStatus
	// Excluded reports whether the operator's list for the target leaves out the
	// object of a stored call.
	Excluded func(in ports.Integration, tool string, summary map[string]any) bool
	// TicketURL returns the operator-configured link to a resource, or nil.
	TicketURL func(in ports.Integration, resource string) *string
	Ready     func(context.Context) error
	Assets    fs.FS
	Metrics   *telemetry.Metrics
	Log       *slog.Logger
}

// Server is the management API.
type Server struct {
	cfg       Config
	sessions  *identity.Sessions
	provider  Provider
	store     Store
	config    ports.ConfigStore
	evidence  ports.Investigation
	ledger    identity.Appender
	auditKeys evidence.Keyring
	catalog   ports.Catalog
	tools     map[string]policy.Tool
	registry  *rules.Registry
	status    func(ports.Integration) ports.ConnectorStatus
	excluded  func(ports.Integration, string, map[string]any) bool
	ticket    func(ports.Integration, string) *string
	ready     func(context.Context) error
	assets    fs.FS
	metrics   *telemetry.Metrics
	log       *slog.Logger
	signIns   *rate.Limiter
	cursors   callCursors
	started   time.Time
	// One comparison and one dry run at a time. Votes and revocations then always
	// find a free connection, and their answers need memory only once.
	comparing, repeating chan struct{}
}

// New returns a Server.
func New(cfg Config, d Deps) (*Server, error) {
	cursors, err := newCallCursors()
	if err != nil {
		return nil, err
	}
	tools, err := PolicyTools(d.Catalog)
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, sessions: d.Sessions, provider: d.Provider, store: d.Store, config: d.Store, evidence: d.Store, ledger: d.Ledger, auditKeys: d.AuditKeys,
		catalog: d.Catalog, tools: tools, registry: d.Registry, status: d.Status, excluded: d.Excluded, ticket: d.TicketURL, ready: d.Ready, assets: d.Assets, metrics: d.Metrics, log: d.Log,
		signIns: rate.NewLimiter(1, 10), cursors: cursors, started: time.Now().UTC(),
		comparing: make(chan struct{}, 1), repeating: make(chan struct{}, 1)}, nil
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
	mux.HandleFunc("GET /api/v1/calls", s.signedIn(s.calls, Analyst, Operator, Developer))
	mux.HandleFunc("GET /api/v1/calls/{call_id}", s.signedIn(s.call, Analyst, Operator, Developer, Reviewer))
	mux.HandleFunc("POST /api/v1/calls/{call_id}/reconcile", s.signedIn(s.reconcile, Operator))
	mux.HandleFunc("GET /api/v1/approvals", s.signedIn(s.approvals, Reviewer, Analyst, Operator))
	mux.HandleFunc("GET /api/v1/approvals/{approval_id}", s.signedIn(s.approval, Reviewer, Analyst, Operator))
	mux.HandleFunc("POST /api/v1/approvals/{approval_id}/vote", s.signedIn(s.vote))
	mux.HandleFunc("GET /api/v1/agents", s.signedIn(s.agents, Analyst, Operator, Developer))
	mux.HandleFunc("POST /api/v1/agents", s.signedIn(s.createAgent, Operator))
	mux.HandleFunc("GET /api/v1/agents/{agent_id}", s.signedIn(s.agent, Analyst, Operator, Developer))
	mux.HandleFunc("PATCH /api/v1/agents/{agent_id}", s.signedIn(s.patchAgent, Operator))
	mux.HandleFunc("POST /api/v1/agents/{agent_id}/rotate", s.signedIn(s.rotateAgent, Operator))
	mux.HandleFunc("GET /api/v1/people", s.signedIn(s.people, Operator))
	mux.HandleFunc("GET /api/v1/integrations", s.signedIn(s.integrations, Analyst, Operator, Developer))
	mux.HandleFunc("GET /api/v1/policies", s.signedIn(s.policies, Analyst, Operator))
	mux.HandleFunc("POST /api/v1/policies", s.signedIn(s.publish, Operator))
	mux.HandleFunc("GET /api/v1/policies/active", s.signedIn(s.policy, Analyst, Operator))
	mux.HandleFunc("GET /api/v1/policies/{revision}", s.signedIn(s.policy, Analyst, Operator))
	mux.HandleFunc("POST /api/v1/policies/preview", s.signedIn(s.inTurn(s.comparing, s.preview), Operator))
	mux.HandleFunc("POST /api/v1/policies/dry-run", s.signedIn(s.inTurn(s.repeating, s.dryRun), Operator))
	mux.HandleFunc("GET /api/v1/health", s.signedIn(s.health, Analyst, Operator))
	if s.provider != nil {
		mux.HandleFunc("GET /auth/login", s.login)
		mux.HandleFunc("GET /auth/callback", s.callback)
	}
	mux.HandleFunc("/auth/", func(w http.ResponseWriter, _ *http.Request) { wire.Fail(w, http.StatusNotFound, model.ReasonNotFound) })
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { wire.Fail(w, http.StatusNotFound, model.ReasonNotFound) })
	mux.Handle("/", s.ui())
	return s.origin(mux)
}

func (s *Server) features() []string {
	out := []string{"events", "agents", "integrations", "policies", "health", "approvals", "reconcile"}
	if s.cfg.MCP != nil {
		out = append(out, "mcp")
	}
	return out
}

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

// backgroundHeader marks a poll that no person caused. An open but unattended
// page then reaches the idle limit.
const backgroundHeader = "Aegis-Background"

type handler func(w http.ResponseWriter, r *http.Request, p identity.Principal)

// signedIn requires a session, one of the roles if any are given, and a CSRF
// token for changes.
func (s *Server) signedIn(next handler, roles ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Deadline)
		defer cancel()
		r = r.WithContext(ctx)
		p, err := s.sessions.Authenticate(ctx, s.cookie(r), r.Header.Get(backgroundHeader) == "")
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

// inTurn lets one request at a time through. The others wait for a third of their
// time, so that enough of it is left for the work.
func (s *Server) inTurn(turn chan struct{}, next handler) handler {
	return func(w http.ResponseWriter, r *http.Request, p identity.Principal) {
		patience, cancel := context.WithTimeout(r.Context(), s.cfg.Deadline/3)
		defer cancel()
		select {
		case turn <- struct{}{}:
			defer func() { <-turn }()
			next(w, r, p)
		case <-patience.Done():
			s.fail(w, r, ports.ErrBusy)
		}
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
		s.report(r, err)
		wire.Fail(w, http.StatusServiceUnavailable, model.ReasonOverloaded)
	default:
		s.report(r, err)
		wire.Fail(w, http.StatusServiceUnavailable, model.ReasonStorageUnavailable)
	}
}

// report counts a storage failure and logs its cause.
func (s *Server) report(r *http.Request, err error) {
	if errors.Is(err, ports.ErrBusy) {
		s.metrics.Count(telemetry.Overloaded)
		return
	}
	wire.StorageFailed(r.Context(), s.metrics)
	if errors.Is(err, ports.ErrSchema) {
		s.log.Error("this binary does not fit the database schema", "error", err.Error(), "request_id", wire.RequestID(r.Context()))
	} else if !wire.ClientGone(r.Context()) {
		s.log.Warn("management storage failure", "request_id", wire.RequestID(r.Context()))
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
