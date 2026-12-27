package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/internal/review"
	"github.com/Bol-F/Aegis/internal/strict"
	"github.com/Bol-F/Aegis/migrations"
)

// Config is the operator-owned process configuration. It names secret files
// and never contains a secret.
type Config struct {
	TenantID   uuid.UUID `json:"tenant_id"`
	TenantSlug string    `json:"tenant_slug"`
	// Mode is demo or pilot. Demo is a local loopback installation only.
	Mode string `json:"mode"`
	// Container confirms that the published ports are restricted by the
	// container runtime, which the process cannot see.
	Container  bool           `json:"container"`
	SecretsDir string         `json:"secrets_dir"`
	Database   DatabaseConfig `json:"database"`
	Agent      ListenerConfig `json:"agent_listener"`
	Management ListenerConfig `json:"management_listener"`
	Limits     LimitsConfig   `json:"limits"`
	Reviews    ReviewsConfig  `json:"reviews"`
	// Notifications tell people about new reviews. Without them nobody is told.
	Notifications *NotificationsConfig `json:"notifications"`
	// Targets are the approved destinations by name.
	Targets map[string]TargetConfig `json:"targets"`
	OIDC    *OIDCConfig             `json:"oidc"`
	// MCP adds the read tools for OAuth clients to the agent listener.
	MCP *MCPConfig `json:"mcp"`
	// Verifier serves the independent evidence job.
	Verifier *VerifierConfig `json:"verifier_listener"`
	// CheckpointsRequired keeps dispatch closed after each start until the
	// verifier has confirmed the ledger.
	CheckpointsRequired bool `json:"checkpoints_required"`

	// connectors replaces the built-in ones. Only tests set it.
	connectors []spec.Connector
}

// VerifierConfig describes the evidence listener. It always uses mutual TLS.
type VerifierConfig struct {
	Address string   `json:"address"`
	Hosts   []string `json:"hosts"`
	TLSCert string   `json:"tls_cert"`
	TLSKey  string   `json:"tls_key"`
	// ClientCA issues the verifier's certificate and ClientName is its common
	// name.
	ClientCA   string `json:"client_ca"`
	ClientName string `json:"client_name"`
}

// DatabaseConfig locates PostgreSQL. Role names are fixed.
type DatabaseConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Name     string `json:"name"`
	SSLMode  string `json:"sslmode"`
	RootCert string `json:"root_cert"`
	// SpaceGB is what the database may take on its disk. Aegis cannot see the
	// disk, so it warns before the database reaches this size.
	SpaceGB int `json:"space_gb"`
}

// ListenerConfig describes one HTTP listener.
type ListenerConfig struct {
	Address string `json:"address"`
	// Hosts are the accepted Host headers, including the port.
	Hosts []string `json:"hosts"`
	// Origins are the accepted browser origins.
	Origins []string `json:"origins"`
	TLSCert string   `json:"tls_cert"`
	TLSKey  string   `json:"tls_key"`
}

// LimitsConfig overrides the documented defaults. Zero keeps the default.
type LimitsConfig struct {
	AdmissionDeadlineMS int     `json:"admission_deadline_ms"`
	Concurrent          int     `json:"concurrent_requests"`
	AgentPerSecond      float64 `json:"agent_requests_per_second"`
	AgentBurst          int     `json:"agent_burst"`
}

// ReviewsConfig sets how long a review and its result last. Zero keeps the
// default.
type ReviewsConfig struct {
	// Minutes is the time that reviewers have.
	Minutes int `json:"minutes"`
	// UseMinutes is the time that the agent has to use an approval.
	UseMinutes int `json:"use_minutes"`
}

func (r ReviewsConfig) check() error {
	const decide, use = int(review.MaxDecide / time.Minute), int(review.MaxUse / time.Minute)
	if r.Minutes < 1 || r.Minutes > decide || r.UseMinutes < 1 || r.UseMinutes > use {
		return fmt.Errorf("reviews need minutes from 1 to %d and use_minutes from 1 to %d", decide, use)
	}
	return nil
}

func (r ReviewsConfig) times() review.Times {
	return review.Times{Decide: time.Duration(r.Minutes) * time.Minute, Use: time.Duration(r.UseMinutes) * time.Minute}
}

const (
	modeDemo  = "demo"
	modePilot = "pilot"
)

func loadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read configuration: %w", err)
	}
	var c Config
	if err := strict.Decode(data, &c); err != nil {
		return Config{}, fmt.Errorf("configuration %s: %w", path, err)
	}
	c.defaults()
	return c, c.validate()
}

func (c *Config) defaults() {
	set := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	set(&c.Limits.AdmissionDeadlineMS, 100)
	set(&c.Limits.Concurrent, 32)
	set(&c.Limits.AgentBurst, 20)
	set(&c.Reviews.Minutes, 5)
	set(&c.Reviews.UseMinutes, 5)
	if c.Limits.AgentPerSecond == 0 {
		c.Limits.AgentPerSecond = 10
	}
}

func (c *Config) validate() error {
	switch {
	case c.TenantID == uuid.Nil():
		return errors.New("configuration needs tenant_id")
	case c.TenantSlug == "":
		return errors.New("configuration needs tenant_slug")
	case c.Mode != modeDemo && c.Mode != modePilot:
		return errors.New("mode must be demo or pilot")
	case c.SecretsDir == "":
		return errors.New("configuration needs secrets_dir")
	case c.Database.Host == "" || c.Database.Name == "" || c.Database.Port < 1 || c.Database.Port > 65535:
		return errors.New("configuration needs database host, port and name")
	case c.Database.SpaceGB < 0 || c.Database.SpaceGB > 1<<20:
		return errors.New("database space_gb must be between 1 and 1048576, or absent")
	case !slices.Contains([]string{"disable", "require", "verify-ca", "verify-full"}, c.Database.SSLMode):
		return errors.New("database sslmode must be disable, require, verify-ca or verify-full")
	case c.Mode == modePilot && c.Database.SSLMode != "verify-full":
		return errors.New("pilot mode needs database sslmode verify-full")
	case c.Limits.AdmissionDeadlineMS < 10 || c.Limits.AdmissionDeadlineMS > 5000:
		return errors.New("admission_deadline_ms must be between 10 and 5000")
	case c.Limits.Concurrent < 1 || c.Limits.Concurrent > 1024 || c.Limits.AgentPerSecond <= 0 || c.Limits.AgentBurst < 1:
		return errors.New("limits must be positive and bounded")
	}
	if err := c.Reviews.check(); err != nil {
		return err
	}
	for name, l := range map[string]ListenerConfig{"agent_listener": c.Agent, "management_listener": c.Management} {
		if err := c.validateListener(name, l); err != nil {
			return err
		}
	}
	for name, t := range c.Targets {
		if _, err := c.networks(name, t); err != nil {
			return err
		}
		if err := c.validateTicketURL(name, t.TicketURL); err != nil {
			return err
		}
	}
	if err := c.validateVerifier(); err != nil {
		return err
	}
	if err := c.validateMCP(); err != nil {
		return err
	}
	if err := c.validateNotifications(); err != nil {
		return err
	}
	return c.validateOIDC()
}

func (c *Config) validateVerifier() error {
	v := c.Verifier
	if v == nil {
		if c.CheckpointsRequired {
			return errors.New("checkpoints_required needs verifier_listener")
		}
	} else if v.TLSCert == "" || v.TLSKey == "" || v.ClientCA == "" || v.ClientName == "" {
		return errors.New("verifier_listener needs tls_cert, tls_key, client_ca and client_name")
	} else if err := exactHosts("verifier_listener", v.Address, v.Hosts); err != nil {
		return err
	}
	if c.Mode == modePilot && !c.CheckpointsRequired {
		return errors.New("pilot mode needs checkpoints_required")
	}
	return nil
}

func exactHosts(name, address string, hosts []string) error {
	if _, _, err := net.SplitHostPort(address); err != nil || len(hosts) == 0 {
		return fmt.Errorf("%s needs an address and at least one accepted host", name)
	}
	for _, h := range hosts {
		if h != strings.ToLower(h) || strings.ContainsAny(h, "*/ ") {
			return fmt.Errorf("%s hosts must be exact lower-case names", name)
		}
	}
	return nil
}

func (c *Config) validateListener(name string, l ListenerConfig) error {
	if err := exactHosts(name, l.Address, l.Hosts); err != nil {
		return err
	}
	host, _, _ := net.SplitHostPort(l.Address)
	if name == "management_listener" && len(l.Origins) == 0 {
		return fmt.Errorf("%s needs at least one accepted origin", name)
	}
	secure := l.TLSCert != "" && l.TLSKey != ""
	if (l.TLSCert != "") != (l.TLSKey != "") {
		return fmt.Errorf("%s needs both tls_cert and tls_key", name)
	}
	if c.Mode == modePilot && !secure {
		return fmt.Errorf("pilot mode needs TLS on %s", name)
	}
	if c.Mode == modeDemo {
		ip := net.ParseIP(host)
		if !c.Container && !(host == "localhost" || (ip != nil && ip.IsLoopback())) {
			return fmt.Errorf("demo mode accepts only a loopback address for %s", name)
		}
		for _, h := range l.Hosts {
			n, _, err := net.SplitHostPort(h)
			if err != nil || (n != "localhost" && n != "127.0.0.1") {
				return fmt.Errorf("demo mode accepts only localhost and 127.0.0.1 as hosts of %s", name)
			}
		}
	}
	return nil
}

func (c *Config) spaceBytes() int64 { return int64(c.Database.SpaceGB) << 30 }

func (c *Config) deadline() time.Duration {
	return time.Duration(c.Limits.AdmissionDeadlineMS) * time.Millisecond
}

// Secret file names.
const (
	fileAdminPassword   = "postgres_admin_password"
	fileOwnerPassword   = "db_owner_password"
	fileEnforcePassword = "db_enforce_password"
	fileManagePassword  = "db_manage_password"
	fileExportPassword  = "db_export_password"
	fileBindingKey      = "action_binding.key"
	fileSigningKey      = "audit_signing.key"
	fileVerifyKey       = "audit_verify.pub"
	fileAgentToken      = "agent.token"
	fileReaderToken     = "reader.token"
)

// secret reads one secret file and drops surrounding whitespace.
func (c *Config) secret(name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(c.SecretsDir, name))
	if err != nil {
		return "", fmt.Errorf("secret file %s is not readable", name)
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", fmt.Errorf("secret file %s is empty", name)
	}
	return value, nil
}

// Database roles.
const (
	roleOwner   = "aegis_owner"
	roleEnforce = "aegis_enforce"
	roleManage  = "aegis_manage"
	roleExport  = "aegis_export"
)

// stallLimit is far above every pause inside a transaction. The longest
// deadline of an online one is five seconds in all.
const stallLimit = 5 * time.Second

func (c *Config) open(ctx context.Context, role, passwordFile string, conns int32, timeout time.Duration) (*postgres.DB, error) {
	password, err := c.secret(passwordFile)
	if err != nil {
		return nil, err
	}
	all, err := postgres.LoadMigrations(migrations.Files)
	if err != nil {
		return nil, err
	}
	stall := stallLimit
	if role == roleExport {
		// An export writes its file inside the transaction, however long that takes.
		stall = 0
	}
	db, err := postgres.Open(ctx, postgres.Options{Host: c.Database.Host, Port: c.Database.Port, Database: c.Database.Name,
		SSLMode: c.Database.SSLMode, RootCert: c.Database.RootCert, User: role, Password: password, MaxConns: conns, Timeout: timeout, Stall: stall}, c.TenantID)
	if err != nil {
		return nil, err
	}
	db.Knows(len(all))
	return db, nil
}

func (c *Config) catalog() (*connectors.Catalog, error) {
	if c.connectors != nil {
		return connectors.NewCatalog(c.connectors)
	}
	return connectors.NewCatalog(connectors.BuiltIn())
}

// flags parses a mode's flags. Every mode that needs configuration shares the
// same flag name.
func flags(mode string, args []string, define func(*flag.FlagSet)) error {
	fs := flag.NewFlagSet("aegis "+mode, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	define(fs)
	if err := fs.Parse(args); err != nil {
		return &exitError{2, fmt.Errorf("%s: %w", mode, err)}
	}
	if fs.NArg() != 0 {
		return &exitError{2, fmt.Errorf("%s takes no positional arguments", mode)}
	}
	return nil
}

func configFlag(mode string, args []string) (Config, error) {
	var path string
	if err := flags(mode, args, func(fs *flag.FlagSet) { fs.StringVar(&path, "config", "/etc/aegis/aegis.json", "configuration file") }); err != nil {
		return Config{}, err
	}
	return loadConfig(path)
}
