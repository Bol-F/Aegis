package identity

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	json "encoding/json/v2"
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
	// maxSpent bounds the memory of finished attempts.
	maxSpent        = 4096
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
	seal   cipher.AEAD

	// discovery is held during a fetch, so waiting requests share its result.
	discovery sync.Mutex
	provider  *oidc.Provider
	nextTry   time.Time

	mu    sync.Mutex
	spent map[string]time.Time
}

// attempt is an unfinished sign-in. It exists only inside a sealed cookie. If
// the server remembered it, anonymous requests could push out real people.
type attempt struct {
	State    string    `json:"s"`
	Nonce    string    `json:"n"`
	Verifier string    `json:"v"`
	Expires  time.Time `json:"e"`
}

// sealed separates this use of the key from any other.
var sealed = []byte("aegis.sign-in.v1")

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
	// A restart ends open sign-ins, so the key never leaves this process.
	var key [32]byte
	_, _ = rand.Read(key[:]) // crypto/rand.Read never returns an error.
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Provider{cfg: cfg, client: client, seal: seal, spent: map[string]time.Time{}}, nil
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
	p.discovery.Lock()
	defer p.discovery.Unlock()
	if p.provider == nil {
		if time.Now().Before(p.nextTry) {
			return nil, nil, ErrProvider
		}
		// The key set keeps this context, so it must outlive the request.
		found, err := oidc.NewProvider(oidc.ClientContext(context.WithoutCancel(ctx), p.client), p.cfg.Issuer)
		if err != nil {
			p.nextTry = time.Now().Add(failurePause)
			return nil, nil, ErrProvider
		}
		p.provider = found
	}
	return p.provider, &oauth2.Config{ClientID: p.cfg.ClientID, ClientSecret: p.cfg.ClientSecret, RedirectURL: p.cfg.RedirectURL,
		Endpoint: p.provider.Endpoint(), Scopes: []string{oidc.ScopeOpenID, "profile"}}, nil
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
	a := attempt{State: random(), Nonce: random(), Verifier: oauth2.GenerateVerifier(), Expires: time.Now().Add(attemptLifetime)}
	plain, err := json.Marshal(a)
	if err != nil {
		return "", "", err
	}
	browser = base64.RawURLEncoding.EncodeToString(p.seal.Seal(nil, nil, plain, sealed))
	return config.AuthCodeURL(a.State, oidc.Nonce(a.Nonce), oauth2.S256ChallengeOption(a.Verifier)), browser, nil
}

// take opens the attempt of this browser and marks it as used.
func (p *Provider) take(state, browser string) (attempt, bool) {
	var a attempt
	raw, err := base64.RawURLEncoding.DecodeString(browser)
	if err != nil {
		return a, false
	}
	plain, err := p.seal.Open(nil, nil, raw, sealed)
	if err != nil || json.Unmarshal(plain, &a) != nil || subtle.ConstantTimeCompare([]byte(a.State), []byte(state)) != 1 {
		return attempt{}, false
	}
	now := time.Now()
	return a, now.Before(a.Expires) && p.spend(a, now)
}

// spend returns false for an attempt that was used before. A full memory
// forgets the oldest one. The provider still accepts each code only once.
func (p *Provider) spend(a attempt, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, used := p.spent[a.State]; used {
		return false
	}
	if len(p.spent) >= maxSpent {
		oldest := ""
		for state, expires := range p.spent {
			if now.After(expires) {
				delete(p.spent, state)
			} else if oldest == "" || expires.Before(p.spent[oldest]) {
				oldest = state
			}
		}
		if len(p.spent) >= maxSpent {
			delete(p.spent, oldest)
		}
	}
	p.spent[a.State] = a.Expires
	return true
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
	token, err := config.Exchange(ctx, query.Get("code"), oauth2.VerifierOption(a.Verifier))
	if err != nil {
		return Subject{}, ErrProvider
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return Subject{}, ErrProvider
	}
	id, err := provider.Verifier(&oidc.Config{ClientID: p.cfg.ClientID, SupportedSigningAlgs: p.cfg.Algorithms}).Verify(ctx, raw)
	if err != nil || id.Subject == "" || len(id.Subject) > 255 || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(a.Nonce)) != 1 {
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
