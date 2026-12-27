package main

import (
	"context"
	"crypto/tls"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/enforce"
	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/gateway"
	"github.com/Bol-F/Aegis/internal/gateway/mcp"
	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/manage"
	"github.com/Bol-F/Aegis/internal/notify"
	"github.com/Bol-F/Aegis/internal/policy"
	"github.com/Bol-F/Aegis/internal/policy/rules"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/internal/telemetry"
	"github.com/Bol-F/Aegis/internal/wire"
	"github.com/Bol-F/Aegis/migrations"
)

//go:embed all:assets/dist
var bundle embed.FS

// Pool sizes from the capacity budget.
const (
	enforceConns = 8
	manageConns  = 3
	dispatches   = 16
	// outerLimit bounds unauthenticated work per listener.
	outerLimit = 128
	// Sign-in waits for the identity provider, so it does not share the capacity
	// of the people who are signed in.
	signInLimit = 8
	// readyFor is how long a readiness result is reused.
	readyFor = time.Second
)

func runServe(ctx context.Context, args []string) error {
	c, err := configFlag("serve", args)
	if err != nil {
		return err
	}
	app, err := build(ctx, c, logger())
	if err != nil {
		return err
	}
	defer app.close()
	go app.core.Run(ctx)
	if app.sender != nil {
		go app.sender.Run(ctx)
	}
	if app.space != nil {
		go app.space.run(ctx)
	}
	return app.serve(ctx)
}

// app is a complete, checked process that has not started listening.
type app struct {
	config     Config
	log        *slog.Logger
	agent      http.Handler
	management http.Handler
	evidence   http.Handler // nil without a verifier listener
	core       *enforce.Service
	sender     *notify.Sender // nil without a channel
	space      *space         // nil without a configured size
	closers    []func()
}

func (a *app) close() {
	for _, f := range a.closers {
		f()
	}
}

// build wires the process and refuses to start on any mismatch between its
// keys, configuration and database.
func build(ctx context.Context, c Config, log *slog.Logger) (*app, error) {
	a := &app{config: c, log: log}
	ok := false
	defer func() {
		if !ok {
			a.close()
		}
	}()
	binding, err := c.key(fileBindingKey)
	if err != nil {
		return nil, err
	}
	signer, err := c.signer()
	if err != nil {
		return nil, err
	}
	enforceDB, err := c.open(ctx, roleEnforce, fileEnforcePassword, enforceConns, c.deadline())
	if err != nil {
		return nil, err
	}
	a.closers = append(a.closers, enforceDB.Close)
	manageDB, err := c.open(ctx, roleManage, fileManagePassword, manageConns, 2*time.Second)
	if err != nil {
		return nil, err
	}
	a.closers = append(a.closers, manageDB.Close)

	registry := rules.BuiltIn()
	catalog, err := c.catalog()
	if err != nil {
		return nil, err
	}
	targets, err := c.registry(catalog, log)
	if err != nil {
		return nil, err
	}
	all, err := postgres.LoadMigrations(migrations.Files)
	if err != nil {
		return nil, err
	}
	store := postgres.ManageStore{DB: manageDB}
	ready := func(ctx context.Context) error {
		return checkState(ctx, c, store, enforceDB, len(all), evidence.KeyID(binding), registry)
	}
	startCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := ready(startCtx); err != nil {
		return nil, fmt.Errorf("refusing to start: %w", err)
	}
	if key, err := store.HeadKeyID(startCtx); err != nil {
		return nil, fmt.Errorf("refusing to start: %w", err)
	} else if key != signer.KeyID() {
		return nil, errors.New("refusing to start: the audit signing key does not match the ledger")
	}

	var gate *evidence.Gate
	if c.CheckpointsRequired {
		seq, database, now, err := store.LedgerPosition(startCtx)
		if err != nil {
			return nil, fmt.Errorf("refusing to start: %w", err)
		}
		gate = evidence.NewGate(database, now, seq)
	}

	status := connectorStatus(catalog, targets)
	found, err := store.Integrations(startCtx)
	if err != nil {
		return nil, fmt.Errorf("refusing to start: %w", err)
	}
	for _, i := range found {
		if set := status(i.Integration).ToolSet; set.Outdated() {
			log.Warn("integration has another tool set than this release, run aegis admin apply", "integration", i.Slug, "tool_set", set)
		} else if i.Connector != connectors.DisabledKind && !targets.Reaches(i.Integration) {
			log.Warn("integration has no target that speaks its connector, so nothing is sent", "integration", i.Slug, "connector", i.Connector, "target", i.TargetRef)
		}
	}
	if c.MCP != nil && !slices.ContainsFunc(found, func(i ports.IntegrationRecord) bool {
		return i.Slug == c.MCP.Integration && slices.ContainsFunc(status(i.Integration).Tools, func(t ports.ToolStatus) bool {
			return t.DispatchEnabled && mcp.Exposed(t.Tool)
		})
	}) {
		log.Warn("the MCP endpoint serves exactly one integration, and this one offers it no tool", "integration", c.MCP.Integration)
	}

	if limit := c.spaceBytes(); limit != 0 {
		a.space = &space{size: store.DatabaseSize, limit: limit, log: log}
	}
	metrics := telemetry.New()
	writer := evidence.NewWriter(c.TenantID, signer)
	enforceStore := postgres.EnforceStore{DB: enforceDB}
	core, err := enforce.New(enforce.Config{Tenant: c.TenantID, BindingKey: binding, Deadline: c.deadline(), Dispatches: dispatches, Gate: gate, Review: c.Reviews.times(), Notify: c.Notifications != nil}, enforceStore, targets, registry, writer, metrics, log)
	if err != nil {
		return nil, err
	}
	a.core = core
	if bot, err := c.bot(); err != nil {
		return nil, err
	} else if bot != nil {
		// The sender may wait for the database, and must not take a connection
		// from the decisions meanwhile.
		db, err := c.open(ctx, roleEnforce, fileEnforcePassword, 1, c.deadline())
		if err != nil {
			return nil, err
		}
		a.closers = append(a.closers, db.Close)
		a.sender = notify.New(postgres.EnforceStore{DB: db}, bot, c.Notifications.ConsoleURL, metrics, log)
	}
	gw := gateway.New(identity.NewAgents(enforceStore, time.Now), core, catalog, gateway.Limits{Concurrent: c.Limits.Concurrent,
		PerSecond: c.Limits.AgentPerSecond, Burst: c.Limits.AgentBurst, AuthDeadline: c.deadline()}, metrics)
	agentMux := http.NewServeMux()
	gw.Register(agentMux)
	var tools *mcp.Server
	if c.MCP != nil {
		auth, err := c.workloads(enforceStore)
		if err != nil {
			return nil, err
		}
		if tools, err = mcp.New(mcp.Config{Resource: c.MCP.Resource, Issuer: c.MCP.Issuer, Integration: c.MCP.Integration, Origins: c.MCP.Origins,
			AuthDeadline: max(c.deadline(), time.Second), Checks: c.Limits.Concurrent, Server: version}, auth, core, gw, catalog, metrics); err != nil {
			return nil, err
		}
		tools.Register(agentMux)
	}
	a.agent = wire.Guard(wire.Limit(agentMux, outerLimit, metrics), c.Agent.Hosts, metrics, log)

	assets, err := fs.Sub(bundle, "assets/dist")
	if err != nil {
		return nil, err
	}
	auditKeys, err := c.auditKeys()
	if err != nil {
		return nil, err
	}
	link := func(in ports.Integration, resource string) *string { return c.ticketLink(catalog.Page, in, resource) }
	deps := manage.Deps{Sessions: identity.NewSessions(store, writer), Store: store, Ledger: writer, AuditKeys: auditKeys, Catalog: catalog, Registry: registry,
		Status: status, Excluded: excluded(catalog, targets), TicketURL: link, Ready: (&readiness{check: ready}).get, Assets: assets, Metrics: metrics, Log: log}
	if provider, err := c.provider(); err != nil {
		return nil, err
	} else if provider != nil {
		deps.Provider = provider
	}
	settings := manage.Config{Demo: c.Mode == modeDemo, Secure: c.Management.TLSCert != "", Origins: c.Management.Origins,
		Deadline: 3 * time.Second, Tenant: c.TenantSlug, TenantID: c.TenantID, Gate: gate, Space: c.spaceBytes()}
	if c.Verifier != nil {
		settings.Verifier = c.Verifier.ClientName
	}
	if tools != nil {
		settings.MCPIntegration = c.MCP.Integration
		settings.MCP = &manage.MCPInfo{URL: c.MCP.Resource, Issuer: c.MCP.Issuer, Scope: mcp.Scope, ProtocolVersion: mcp.Version, Tools: tools.ToolNames()}
	}
	server, err := manage.New(settings, deps)
	if err != nil {
		return nil, err
	}
	routes, front := server.Routes(), http.NewServeMux()
	// Probes must always answer. They have no limit because they do no work of
	// their own: readiness is shared.
	front.Handle("/livez", routes)
	front.Handle("/readyz", routes)
	front.Handle("/auth/", wire.Limit(routes, signInLimit, metrics))
	front.Handle("/", wire.Limit(routes, outerLimit, metrics))
	a.management = wire.Guard(front, c.Management.Hosts, metrics, log)
	if c.Verifier != nil {
		// One job uses this listener, so it needs little capacity.
		a.evidence = wire.Guard(wire.Limit(server.EvidenceRoutes(), 2, metrics), c.Verifier.Hosts, metrics, log)
	}
	ok = true
	return a, nil
}

// checkState compares the database with this process. It also serves readyz.
func checkState(ctx context.Context, c Config, store postgres.ManageStore, enforceDB *postgres.DB, schema int, bindingID string, registry *rules.Registry) error {
	if err := store.CheckSchema(ctx, schema); err != nil {
		return err
	}
	state, err := store.ServingState(ctx)
	if err != nil {
		return errors.New("the database has no usable tenant, schema or active policy")
	}
	switch {
	case state.TenantSlug != c.TenantSlug:
		return errors.New("the configured tenant does not match the database")
	case state.BindingKeyID != bindingID:
		return errors.New("the action binding key does not match the database")
	case state.Exposed != 0:
		return errors.New("tables or functions of the database have another owner or lost their protection: restore the backup with its owners and privileges, as docs/OPERATIONS.md describes")
	case state.FreeLocks != 0:
		return errors.New("aegis_manage or aegis_export may take advisory locks and could stop every decision: run the last statements of deploy/postgres/10-roles.sh in this database as the superuser")
	}
	if _, err := policy.Compile(state.Policy.Content, state.Policy.Digest, registry); err != nil {
		return errors.New("the active policy cannot be evaluated")
	}
	if err := enforceDB.CheckDurability(ctx); err != nil {
		return fmt.Errorf("the enforcement database role is not usable: %w", err)
	}
	return nil
}

func (a *app) serve(ctx context.Context) error {
	listeners := []ListenerConfig{a.config.Agent, a.config.Management}
	servers := []*http.Server{
		a.server(a.config.Agent, a.agent),
		a.server(a.config.Management, a.management),
	}
	if a.evidence != nil {
		l, s, err := a.evidenceServer()
		if err != nil {
			return err
		}
		listeners, servers = append(listeners, l), append(servers, s)
	}
	failed := make(chan error, len(servers))
	for i, s := range servers {
		l := listeners[i]
		go func() {
			var err error
			if l.TLSCert != "" {
				err = s.ListenAndServeTLS(l.TLSCert, l.TLSKey)
			} else {
				err = s.ListenAndServe()
			}
			if !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		}()
	}
	a.log.Info("serving", "mode", a.config.Mode, "agent", a.config.Agent.Address, "management", a.config.Management.Address)
	var err error
	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		err = errors.Join(err, s.Shutdown(stop))
	}
	return err
}

func (a *app) server(l ListenerConfig, h http.Handler) *http.Server {
	return &http.Server{
		Addr: l.Address, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		ErrorLog:  slog.NewLogLogger(a.log.Handler(), slog.LevelWarn),
	}
}

// evidenceServer requires a certificate from the configured authority on every
// connection.
func (a *app) evidenceServer() (ListenerConfig, *http.Server, error) {
	v := a.config.Verifier
	clients, err := pool(v.ClientCA)
	if err != nil {
		return ListenerConfig{}, nil, err
	}
	l := ListenerConfig{Address: v.Address, Hosts: v.Hosts, TLSCert: v.TLSCert, TLSKey: v.TLSKey}
	s := a.server(l, a.evidence)
	s.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients}
	return l, s, nil
}

// runHealthcheck lets an image without a shell query its own probe.
func runHealthcheck(ctx context.Context, args []string) error {
	var url, host, ca string
	if err := flags("healthcheck", args, func(fs *flag.FlagSet) {
		fs.StringVar(&url, "url", "http://127.0.0.1:8081/readyz", "readiness address")
		fs.StringVar(&host, "host", "127.0.0.1:8081", "accepted host of the listener, and the name in its certificate")
		fs.StringVar(&ca, "ca", "", "certificate authority of the listener")
	}); err != nil {
		return err
	}
	// The answer must be that of the listener, so no proxy and no redirect.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	roots, err := pool(ca)
	if err != nil {
		return &exitError{2, err}
	}
	name := host
	if n, _, err := net.SplitHostPort(host); err == nil {
		name = n
	}
	client.Transport = &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: name}}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if ca != "" && req.URL.Scheme != "https" {
		return &exitError{2, errors.New("--ca needs an https address")}
	}
	req.Host = host
	res, err := client.Do(req)
	if err != nil {
		if _, untrusted := errors.AsType[*tls.CertificateVerificationError](err); untrusted {
			return fmt.Errorf("%w: the certificate of the listener is not valid for %s and this authority", errNotReady, name)
		}
		return errNotReady
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return errNotReady
	}
	return nil
}
