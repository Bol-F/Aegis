package main

import (
	"crypto/x509"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/gateway/mcp"
	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/ports"
)

// TargetConfig is one approved destination. Integration revisions in the
// database refer to it and to its credentials by name only.
type TargetConfig struct {
	// Connector is the kind that the target speaks. Without it the target is a
	// ticket service, as every target was before there was a second kind.
	Connector string `json:"connector"`
	// Settings belong to the connector, which checks them.
	Settings jsontext.Value `json:"settings"`
	Origin   string         `json:"origin"`
	// RootCA is a PEM file with the only trusted issuers.
	RootCA string `json:"root_ca"`
	// Networks are the only address ranges that may be dialed.
	Networks []string `json:"networks"`
	// Public takes the place of Networks for a service on the internet whose
	// addresses change. Without root_ca such a target trusts the public roots of
	// this machine.
	Public bool `json:"public"`
	// Credentials maps names to files in secrets_dir.
	Credentials map[string]string `json:"credentials"`
	// TicketURL is an optional link for reviewers. It must contain one
	// "{resource}". It lives here and not in the database, so a changed row
	// cannot send a reviewer to another site. For github@1 it is
	// "https://github.com/{resource}".
	TicketURL string `json:"ticket_url"`
}

const resourcePlaceholder = "{resource}"

func (c *Config) validateTicketURL(name, link string) error {
	if link == "" {
		return nil
	}
	u, err := url.Parse(strings.Replace(link, resourcePlaceholder, "x", 1))
	if err != nil || u.Host == "" || u.User != nil || strings.Count(link, resourcePlaceholder) != 1 ||
		(u.Scheme != "https" && (c.Mode != modeDemo || u.Scheme != "http" || !loopbackHost(u.Hostname()))) {
		return fmt.Errorf("target %s needs an HTTPS ticket_url with one %s, or HTTP on a loopback name in demo mode", name, resourcePlaceholder)
	}
	return nil
}

// ticketLink builds the reviewer's link for one resource.
func (c *Config) ticketLink(page func(kind, resource string) string, in ports.Integration, resource string) *string {
	link := c.Targets[in.TargetRef].TicketURL
	if link == "" {
		return nil
	}
	link = strings.Replace(link, resourcePlaceholder, page(in.Connector, resource), 1)
	return &link
}

// OIDCConfig is the pre-registered browser client.
type OIDCConfig struct {
	Issuer           string   `json:"issuer"`
	ClientID         string   `json:"client_id"`
	ClientSecretFile string   `json:"client_secret_file"`
	RedirectURL      string   `json:"redirect_url"`
	Algorithms       []string `json:"algorithms"`
	RootCA           string   `json:"root_ca"`
	// ConnectTo is accepted in demo mode only. See identity.HTTPConfig.
	ConnectTo string `json:"connect_to"`
}

var signatureAlgorithms = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA"}

func loopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// validateIssuer allows plain HTTP only for the local lab.
func (c *Config) validateIssuer(name, issuer, connectTo string, algorithms []string) error {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || (u.Scheme != "https" && (c.Mode != modeDemo || u.Scheme != "http" || !loopbackHost(u.Hostname()))) {
		return fmt.Errorf("%s issuer must use HTTPS, or HTTP on a loopback name in demo mode", name)
	}
	if connectTo != "" && c.Mode != modeDemo {
		return fmt.Errorf("%s connect_to is only for demo mode", name)
	}
	if len(algorithms) == 0 {
		return fmt.Errorf("%s needs pinned algorithms", name)
	}
	for _, a := range algorithms {
		if !slices.Contains(signatureAlgorithms, a) {
			return fmt.Errorf("%s accepts only asymmetric signature algorithms", name)
		}
	}
	return nil
}

func (c *Config) validateOIDC() error {
	o := c.OIDC
	if o == nil {
		if c.Mode == modePilot {
			return errors.New("pilot mode needs oidc")
		}
		return nil
	}
	if err := c.validateIssuer("oidc", o.Issuer, o.ConnectTo, o.Algorithms); err != nil {
		return err
	}
	u, err := url.Parse(o.RedirectURL)
	if err != nil || u.Path != "/auth/callback" || u.RawQuery != "" || !slices.Contains(c.Management.Origins, u.Scheme+"://"+u.Host) {
		return errors.New("oidc redirect_url must be /auth/callback on an accepted management origin")
	}
	if o.ClientID == "" || o.ClientSecretFile == "" {
		return errors.New("oidc needs client_id and client_secret_file")
	}
	return nil
}

// MCPConfig describes the MCP endpoint and the authorization server that issues
// its access tokens.
type MCPConfig struct {
	// Resource is the exact URL that clients use. It is also the audience of
	// their tokens.
	Resource string `json:"resource"`
	// Integration is the slug of the one integration that the endpoint serves.
	// Another integration needs another process, because a token names only the
	// resource and a tool name says nothing about the integration.
	Integration string   `json:"integration"`
	Issuer      string   `json:"issuer"`
	Algorithms  []string `json:"algorithms"`
	RootCA      string   `json:"root_ca"`
	// ConnectTo is accepted in demo mode only. See identity.HTTPConfig.
	ConnectTo string `json:"connect_to"`
	// Origins are browser origins that may call the endpoint.
	Origins []string `json:"origins"`
}

func (c *Config) validateMCP() error {
	m := c.MCP
	if m == nil {
		return nil
	}
	if err := c.validateIssuer("mcp", m.Issuer, m.ConnectTo, m.Algorithms); err != nil {
		return err
	}
	u, err := url.Parse(m.Resource)
	if err != nil || u.Path != mcp.Path || u.RawQuery != "" || u.User != nil || !slices.Contains(c.Agent.Hosts, u.Host) ||
		(u.Scheme != "https" && (c.Mode != modeDemo || u.Scheme != "http" || !loopbackHost(u.Hostname()))) {
		return fmt.Errorf("mcp resource must be the HTTPS URL of %s on an accepted host of agent_listener", mcp.Path)
	}
	if !slugFormat.MatchString(m.Integration) {
		return errors.New("mcp needs the slug of one integration")
	}
	return nil
}

func (c *Config) workloads(store identity.WorkloadDirectory) (*identity.Workloads, error) {
	roots, err := pool(c.MCP.RootCA)
	if err != nil {
		return nil, err
	}
	return identity.NewWorkloads(identity.WorkloadConfig{Issuer: c.MCP.Issuer, Resource: c.MCP.Resource, Scope: mcp.Scope, Algorithms: c.MCP.Algorithms,
		HTTP: identity.HTTPConfig{RootCAs: roots, ConnectTo: c.MCP.ConnectTo}}, store, time.Now)
}

// localTargets lets a pilot reach a target on this machine. Only a test sets it,
// because everything it starts runs on one machine.
var localTargets bool

func (c *Config) networks(name string, t TargetConfig) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, text := range t.Networks {
		p, err := netip.ParsePrefix(text)
		if err != nil || p != p.Masked() {
			return nil, fmt.Errorf("target %s has an invalid network", name)
		}
		local := p.Overlaps(netip.MustParsePrefix("127.0.0.0/8")) || p.Contains(netip.IPv6Loopback())
		if p.Bits() == 0 || c.Mode == modePilot && local && !localTargets {
			return nil, fmt.Errorf("target %s may not allow every address or loopback", name)
		}
		out = append(out, p)
	}
	return out, nil
}

func pool(path string) (*x509.CertPool, error) {
	if path == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("certificate file %s is not readable", path)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("certificate file %s holds no certificate", path)
	}
	return roots, nil
}

// issuers are the trusted roots of a target. One on the internet can have a
// certificate of any public authority.
func issuers(t TargetConfig) (*x509.CertPool, error) {
	roots, err := pool(t.RootCA)
	if err == nil && roots == nil && t.Public {
		return x509.SystemCertPool()
	}
	return roots, err
}

// plainName keeps configured file names inside the secrets directory.
func plainName(name string) bool {
	return name != "" && !strings.ContainsAny(name, `/\:`) && !strings.HasPrefix(name, ".")
}

func (c *Config) registry(catalog *connectors.Catalog, log *slog.Logger) (*connectors.Registry, error) {
	targets := map[string]connectors.Target{}
	for name, t := range c.Targets {
		networks, err := c.networks(name, t)
		if err != nil {
			return nil, err
		}
		roots, err := issuers(t)
		if err != nil {
			return nil, err
		}
		credentials := map[string]string{}
		for credential, file := range t.Credentials {
			if !plainName(file) {
				return nil, fmt.Errorf("target %s names a credential file outside secrets_dir", name)
			}
			if credentials[credential], err = c.secret(file); err != nil {
				return nil, err
			}
		}
		targets[name] = connectors.Target{Connector: t.Connector, Settings: t.Settings, Origin: t.Origin, RootCAs: roots, Networks: networks, Public: t.Public, Credentials: credentials}
	}
	return connectors.NewRegistry(catalog, targets, log)
}

func (c *Config) provider() (*identity.Provider, error) {
	if c.OIDC == nil {
		return nil, nil
	}
	if !plainName(c.OIDC.ClientSecretFile) {
		return nil, errors.New("oidc client_secret_file must be a name in secrets_dir")
	}
	secret, err := c.secret(c.OIDC.ClientSecretFile)
	if err != nil {
		return nil, err
	}
	roots, err := pool(c.OIDC.RootCA)
	if err != nil {
		return nil, err
	}
	return identity.NewProvider(identity.ProviderConfig{Issuer: c.OIDC.Issuer, ClientID: c.OIDC.ClientID, ClientSecret: secret,
		RedirectURL: c.OIDC.RedirectURL, Algorithms: c.OIDC.Algorithms, HTTP: identity.HTTPConfig{RootCAs: roots, ConnectTo: c.OIDC.ConnectTo}})
}

// excluded reports whether the operator's list for a target leaves out the object
// of a stored call. It sends nothing. A call that this release cannot read is not
// left out, so the policy alone answers for it.
func excluded(catalog *connectors.Catalog, registry *connectors.Registry) func(ports.Integration, string, map[string]any) bool {
	return func(in ports.Integration, name string, summary map[string]any) bool {
		tool, known := catalog.Tool(name)
		if !known || !registry.Enabled(in, name) {
			return false
		}
		raw, err := json.Marshal(summary)
		if err != nil {
			return false
		}
		args, err := tool.Decode(raw)
		return err == nil && !registry.Lists(in, name, args)
	}
}

// connectorStatus describes an integration without giving access to it.
func connectorStatus(catalog *connectors.Catalog, registry *connectors.Registry) func(ports.Integration) ports.ConnectorStatus {
	return func(in ports.Integration) ports.ConnectorStatus {
		out := ports.ConnectorStatus{}
		_, out.ToolSet = catalog.Applied(in)
		offers := catalog.Offers(in.Connector)
		for _, t := range catalog.Tools() {
			// The connector that refuses everything shows all of them, because rules
			// may already name them for the time after it is switched on.
			if in.Connector != connectors.DisabledKind && !slices.Contains(offers, t.Name) {
				continue
			}
			enabled := registry.Enabled(in, t.Name)
			out.Tools = append(out.Tools, ports.ToolStatus{Tool: t, DispatchEnabled: enabled})
			out.DispatchEnabled = out.DispatchEnabled || enabled
		}
		describe := func(name string) string {
			switch {
			case in.Connector == connectors.DisabledKind || name == "":
				return "not_required"
			case registry.Credential(in.TargetRef, name):
				return "configured"
			default:
				return "missing"
			}
		}
		out.ReadCredential, out.WriteCredential = describe(in.ReadCredential), describe(in.WriteCredential)
		return out
	}
}
