// Package issuer is a synthetic OpenID Connect and OAuth 2.0 issuer for tests
// and the local lab. People sign in with one click and no password, so it must
// never face a network that others can reach. Production packages must never
// import it.
//
// The issuer URL has to be known before the first request. With httptest, read
// it from the listener:
//
//	srv := httptest.NewUnstartedServer(nil)
//	iss, err := issuer.New(issuer.Options{IssuerURL: "http://" + srv.Listener.Addr().String(), ...})
//	srv.Config.Handler = iss.Handler()
//	srv.Start()
package issuer

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Client IDs of the lab.
const (
	ConsoleClientID  = "aegis-console"
	ReaderClientID   = "lab-mcp-reader"
	StrangerClientID = "lab-mcp-stranger"
)

// ScopeToolsRead is the only scope that machine clients can get.
const ScopeToolsRead = "tools:read"

// Grant is the single grant type that a client may use.
type Grant string

// Supported grants.
const (
	GrantAuthorizationCode Grant = "authorization_code"
	GrantClientCredentials Grant = "client_credentials"
)

const (
	minSecretLength    = 16
	defaultAccessTTL   = 10 * time.Minute
	defaultIDTokenTTL  = 5 * time.Minute
	defaultCodeTTL     = time.Minute
	maxOutstandingCode = 1000
)

// Client is one pre-registered confidential client.
type Client struct {
	ID           string
	Secret       string
	Grant        Grant
	RedirectURIs []string // Exact values. Only for the code flow.
}

// ConsoleClient returns the browser client of the lab.
func ConsoleClient(secret string, redirectURIs ...string) Client {
	return Client{ID: ConsoleClientID, Secret: secret, Grant: GrantAuthorizationCode, RedirectURIs: redirectURIs}
}

// MachineClient returns a client that authenticates as itself.
func MachineClient(id, secret string) Client {
	return Client{ID: id, Secret: secret, Grant: GrantClientCredentials}
}

// Person is one synthetic account.
type Person struct {
	Subject string
	Name    string
	Note    string   // Shown on the sign-in page only.
	AMR     []string // Nil selects pwd and mfa. An empty list omits the claim.
}

// DefaultPeople returns the synthetic accounts of the lab.
func DefaultPeople() []Person {
	return []Person{
		{Subject: "lab-analyst", Name: "Lab Analyst", Note: "Reads events and calls"},
		{Subject: "lab-operator", Name: "Lab Operator", Note: "Manages agents and policies"},
		{Subject: "lab-reviewer", Name: "Lab Reviewer", Note: "Decides on held calls"},
		{Subject: "lab-owner", Name: "Lab Owner", Note: "Develops and owns the ticket bot"},
		{Subject: "lab-stranger", Name: "Lab Stranger", Note: "Has an account here but no membership"},
	}
}

// Options configures New.
type Options struct {
	IssuerURL  string // Scheme and host only, without a trailing slash.
	Clients    []Client
	People     []Person         // Nil selects DefaultPeople.
	Resources  []string         // RFC 8707 resources that machine clients may name.
	AccessTTL  time.Duration    // Zero selects ten minutes.
	IDTokenTTL time.Duration    // Zero selects five minutes.
	Now        func() time.Time // Nil selects time.Now.
	Logger     *slog.Logger     // Nil discards request logs.
}

// Endpoint names an HTTP endpoint for SetFailure.
type Endpoint string

// Endpoints that can fail on request. EndpointDiscovery covers both metadata
// documents.
const (
	EndpointDiscovery Endpoint = "discovery"
	EndpointJWKS      Endpoint = "jwks"
	EndpointAuthorize Endpoint = "authorize"
	EndpointToken     Endpoint = "token"
)

// Issuer holds the keys, accounts and outstanding codes. Use New.
type Issuer struct {
	url        string
	clients    map[string]registeredClient
	resources  []string
	accessTTL  time.Duration
	idTokenTTL time.Duration
	now        func() time.Time
	log        *slog.Logger

	mu          sync.Mutex
	people      []Person
	keys        []signingKey // Published keys. The last one is current.
	previous    *signingKey  // The key before the last rotation, published or not.
	foreign     signingKey   // Never published.
	codes       map[[sha256.Size]byte]authorizationCode
	idOverride  *MintOptions
	failures    map[Endpoint]failure
	jwksFetches int
}

type registeredClient struct {
	Client
	digest [sha256.Size]byte
}

type failure struct{ status, count int }

// New returns an issuer with a fresh ES256 key.
func New(opts Options) (*Issuer, error) {
	base, err := url.Parse(opts.IssuerURL)
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") ||
		opts.IssuerURL != base.Scheme+"://"+base.Host {
		return nil, errors.New("issuer: the issuer URL must be a scheme and a host without a path")
	}
	if opts.AccessTTL < 0 || opts.IDTokenTTL < 0 {
		return nil, errors.New("issuer: negative token lifetime")
	}
	i := &Issuer{
		url:        opts.IssuerURL,
		clients:    map[string]registeredClient{},
		accessTTL:  opts.AccessTTL,
		idTokenTTL: opts.IDTokenTTL,
		now:        opts.Now,
		log:        opts.Logger,
		codes:      map[[sha256.Size]byte]authorizationCode{},
		failures:   map[Endpoint]failure{},
	}
	if i.accessTTL == 0 {
		i.accessTTL = defaultAccessTTL
	}
	if i.idTokenTTL == 0 {
		i.idTokenTTL = defaultIDTokenTTL
	}
	if i.now == nil {
		i.now = time.Now
	}
	if i.log == nil {
		i.log = slog.New(slog.DiscardHandler)
	}
	for _, c := range opts.Clients {
		if err := i.register(c); err != nil {
			return nil, err
		}
	}
	for _, resource := range opts.Resources {
		if !absoluteURL(resource) {
			return nil, errors.New("issuer: every resource must be an absolute URL without a fragment")
		}
		i.resources = append(i.resources, resource)
	}
	people := opts.People
	if people == nil {
		people = DefaultPeople()
	}
	for _, p := range people {
		if p.Subject == "" || p.Name == "" || i.person(p.Subject) != nil {
			return nil, errors.New("issuer: every person needs a name and a unique subject")
		}
		if p.AMR == nil {
			p.AMR = []string{"pwd", "mfa"}
		}
		p.AMR = slices.Clone(p.AMR)
		i.people = append(i.people, p)
	}
	current, err := newSigningKey()
	if err != nil {
		return nil, err
	}
	if i.foreign, err = newSigningKey(); err != nil {
		return nil, err
	}
	i.keys = []signingKey{current}
	return i, nil
}

func (i *Issuer) register(c Client) error {
	if _, repeated := i.clients[c.ID]; repeated || c.ID == "" {
		return errors.New("issuer: every client needs a unique ID")
	}
	if len(c.Secret) < minSecretLength {
		return fmt.Errorf("issuer: the secret of client %s needs at least %d characters", c.ID, minSecretLength)
	}
	switch c.Grant {
	case GrantAuthorizationCode:
		if len(c.RedirectURIs) == 0 {
			return fmt.Errorf("issuer: client %s needs a redirect URI", c.ID)
		}
		for _, uri := range c.RedirectURIs {
			if !absoluteURL(uri) {
				return fmt.Errorf("issuer: client %s has an invalid redirect URI", c.ID)
			}
		}
	case GrantClientCredentials:
		if len(c.RedirectURIs) != 0 {
			return fmt.Errorf("issuer: client %s cannot have a redirect URI", c.ID)
		}
	default:
		return fmt.Errorf("issuer: client %s has an unknown grant", c.ID)
	}
	c.RedirectURIs = slices.Clone(c.RedirectURIs)
	i.clients[c.ID] = registeredClient{Client: c, digest: sha256.Sum256([]byte(c.Secret))}
	return nil
}

func absoluteURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil && !strings.Contains(s, "#")
}

// person returns the stored account. The caller holds the lock or is New.
func (i *Issuer) person(subject string) *Person {
	for n := range i.people {
		if i.people[n].Subject == subject {
			return &i.people[n]
		}
	}
	return nil
}

// SetAMR changes the authentication methods in later ID tokens of one person.
// Without methods the claim is omitted.
func (i *Issuer) SetAMR(subject string, methods ...string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	p := i.person(subject)
	if p == nil {
		return errors.New("issuer: unknown subject")
	}
	p.AMR = slices.Clone(methods)
	return nil
}

// SetFailure makes the next count requests to an endpoint return status without
// doing anything. A negative count fails until it is cleared. Zero clears.
func (i *Issuer) SetFailure(e Endpoint, status, count int) error {
	switch e {
	case EndpointDiscovery, EndpointJWKS, EndpointAuthorize, EndpointToken:
	default:
		return errors.New("issuer: unknown endpoint")
	}
	if count != 0 && (status < 400 || status > 599) {
		return errors.New("issuer: a failure needs an error status")
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.failures[e] = failure{status: status, count: count}
	return nil
}

func (i *Issuer) takeFailure(e Endpoint) (int, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	f := i.failures[e]
	if f.count == 0 {
		return 0, false
	}
	if f.count > 0 {
		f.count--
		i.failures[e] = f
	}
	return f.status, true
}

// JWKSFetches returns how often the key set was requested, including requests
// that failed on purpose.
func (i *Issuer) JWKSFetches() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.jwksFetches
}
