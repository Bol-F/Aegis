package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	// attemptLifetime is how long a person may take at the provider.
	attemptLifetime = 10 * time.Minute
	maxAttempts     = 4096
	providerTimeout = 10 * time.Second
	providerBody    = 1 << 20
)

var (
	// ErrProvider means that the identity provider could not be used.
	ErrProvider = errors.New("identity provider unavailable")
	// ErrState means that a callback does not belong to this browser.
	ErrState = errors.New("sign-in attempt not recognized")
	// ErrAccessDenied means that the provider refused the sign-in.
	ErrAccessDenied = errors.New("provider refused the sign-in")
)

// ProviderConfig describes one pre-registered OpenID Connect client.
type ProviderConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	// Algorithms are the only accepted ID token signatures.
	Algorithms []string
	HTTP       HTTPConfig
}

// HTTPConfig controls how an issuer is reached.
type HTTPConfig struct {
	// RootCAs replaces the system roots if set.
	RootCAs *x509.CertPool
	// ConnectTo overrides the network address of the issuer's own host and
	// port. Only the local lab uses it, where the browser and the container
	// reach the issuer by different routes.
	ConnectTo string
}

// Subject is a verified provider identity.
type Subject struct {
	Issuer string
	ID     string
	// MFA is true if the provider reports more than one factor.
	MFA bool
}

// Provider runs the authorization code flow with PKCE.
type Provider struct {
	cfg    ProviderConfig
	client *http.Client

	mu       sync.Mutex
	provider *oidc.Provider
	attempts map[string]attempt
}

type attempt struct {
	browser, nonce, verifier string
	expires                  time.Time
}

// NewProvider validates the configuration. Discovery happens on first use, so
// an unavailable provider cannot keep the gateway from starting.
func NewProvider(cfg ProviderConfig) (*Provider, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" || len(cfg.Algorithms) == 0 {
		return nil, errors.New("sign-in needs a client ID, a client secret and pinned algorithms")
	}
	client, err := issuerClient(cfg.Issuer, cfg.HTTP)
	if err != nil {
		return nil, err
	}
	return &Provider{cfg: cfg, client: client, attempts: map[string]attempt{}}, nil
}

// issuerClient talks to one issuer without a proxy and without redirects.
func issuerClient(issuer string, cfg HTTPConfig) (*http.Client, error) {
	u, err := url.Parse(issuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the issuer must be an absolute URL without query or fragment")
	}
	own := u.Host
	if u.Port() == "" {
		own = net.JoinHostPort(u.Hostname(), map[string]string{"https": "443", "http": "80"}[u.Scheme])
	}
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	return &http.Client{
		Timeout: providerTimeout,
		Transport: limitBody{&http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				if cfg.ConnectTo != "" {
					if address != own {
						return nil, errors.New("only the configured issuer may be contacted")
					}
					address = cfg.ConnectTo
				}
				return dialer.DialContext(ctx, network, address)
			},
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: cfg.RootCAs},
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   3 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
			IdleConnTimeout:       time.Minute,
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// limitBody caps every response, because the libraries read whole bodies.
type limitBody struct{ next http.RoundTripper }

func (l limitBody) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := l.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	res.Body = struct {
		io.Reader
		io.Closer
	}{io.LimitReader(res.Body, providerBody), res.Body}
	return res, nil
}

func (p *Provider) discover(ctx context.Context) (*oidc.Provider, *oauth2.Config, error) {
	p.mu.Lock()
	known := p.provider
	p.mu.Unlock()
	if known == nil {
		// The key set keeps this context, so it must outlive the request.
		found, err := oidc.NewProvider(oidc.ClientContext(context.WithoutCancel(ctx), p.client), p.cfg.Issuer)
		if err != nil {
			return nil, nil, ErrProvider
		}
		p.mu.Lock()
		p.provider, known = found, found
		p.mu.Unlock()
	}
	return known, &oauth2.Config{ClientID: p.cfg.ClientID, ClientSecret: p.cfg.ClientSecret, RedirectURL: p.cfg.RedirectURL,
		Endpoint: known.Endpoint(), Scopes: []string{oidc.ScopeOpenID, "profile"}}, nil
}

func random() string {
	var b [32]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never returns an error.
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// Begin starts an attempt. The returned browser value must be stored in a
// cookie, which ties the callback to the browser that started.
func (p *Provider) Begin(ctx context.Context) (redirect, browser string, err error) {
	_, config, err := p.discover(ctx)
	if err != nil {
		return "", "", err
	}
	state := random()
	a := attempt{browser: random(), nonce: random(), verifier: oauth2.GenerateVerifier(), expires: time.Now().Add(attemptLifetime)}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.trim()
	p.attempts[state] = a
	return config.AuthCodeURL(state, oidc.Nonce(a.nonce), oauth2.S256ChallengeOption(a.verifier)), a.browser, nil
}

// trim keeps the attempts bounded by dropping expired and then oldest ones.
func (p *Provider) trim() {
	if len(p.attempts) < maxAttempts {
		return
	}
	now, oldest := time.Now(), ""
	for state, a := range p.attempts {
		if now.After(a.expires) {
			delete(p.attempts, state)
		} else if oldest == "" || a.expires.Before(p.attempts[oldest].expires) {
			oldest = state
		}
	}
	if len(p.attempts) >= maxAttempts {
		delete(p.attempts, oldest)
	}
}

func (p *Provider) take(state, browser string) (attempt, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.attempts[state]
	if !ok || subtle.ConstantTimeCompare([]byte(a.browser), []byte(browser)) != 1 {
		return attempt{}, false
	}
	delete(p.attempts, state)
	return a, time.Now().Before(a.expires)
}

// Finish verifies a callback and returns the signed-in subject.
func (p *Provider) Finish(ctx context.Context, query url.Values, browser string) (Subject, error) {
	for _, name := range []string{"state", "code", "error", "iss"} {
		if len(query[name]) > 1 {
			return Subject{}, ErrState
		}
	}
	a, ok := p.take(query.Get("state"), browser)
	if !ok || (query.Has("iss") && query.Get("iss") != p.cfg.Issuer) {
		return Subject{}, ErrState
	}
	if query.Has("error") || query.Get("code") == "" {
		return Subject{}, ErrAccessDenied
	}
	provider, config, err := p.discover(ctx)
	if err != nil {
		return Subject{}, err
	}
	ctx = oidc.ClientContext(ctx, p.client)
	token, err := config.Exchange(ctx, query.Get("code"), oauth2.VerifierOption(a.verifier))
	if err != nil {
		return Subject{}, ErrProvider
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return Subject{}, ErrProvider
	}
	id, err := provider.Verifier(&oidc.Config{ClientID: p.cfg.ClientID, SupportedSigningAlgs: p.cfg.Algorithms}).Verify(ctx, raw)
	if err != nil || id.Subject == "" || len(id.Subject) > 255 || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(a.nonce)) != 1 {
		return Subject{}, ErrProvider
	}
	var claims struct {
		AuthorizedParty string   `json:"azp"`
		Methods         []string `json:"amr"`
	}
	if err := id.Claims(&claims); err != nil {
		return Subject{}, ErrProvider
	}
	if (len(id.Audience) > 1 || claims.AuthorizedParty != "") && claims.AuthorizedParty != p.cfg.ClientID {
		return Subject{}, ErrProvider
	}
	return Subject{Issuer: id.Issuer, ID: id.Subject, MFA: slices.Contains(claims.Methods, "mfa")}, nil
}
