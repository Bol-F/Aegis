package identity_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/tests/fixtures/issuer"
)

const resource = "https://aegis.example/mcp"

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) time() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type directory struct {
	binding ports.WorkloadBinding
	err     error
}

func (d *directory) WorkloadBinding(_ context.Context, _, clientID string) (ports.WorkloadBinding, error) {
	if clientID != issuer.ReaderClientID {
		return ports.WorkloadBinding{}, ports.ErrNotFound
	}
	return d.binding, d.err
}

type tokens struct {
	t         *testing.T
	issuer    *issuer.Issuer
	server    *httptest.Server
	clock     *clock
	directory *directory
	workloads *identity.Workloads
}

func newTokens(t *testing.T) *tokens {
	t.Helper()
	k := &tokens{t: t, clock: &clock{now: time.Now().Truncate(time.Second)}, directory: &directory{binding: ports.WorkloadBinding{ID: uuid.New(), AgentID: uuid.New(), AgentSlug: "reader", Active: true, Epoch: 3}}}
	k.server = httptest.NewUnstartedServer(nil)
	address := "http://" + k.server.Listener.Addr().String()
	var err error
	k.issuer, err = issuer.New(issuer.Options{IssuerURL: address, Now: k.clock.time, Resources: []string{resource}, Clients: []issuer.Client{issuer.MachineClient(issuer.ReaderClientID, "synthetic-secret-0123456789")}})
	if err != nil {
		t.Fatal(err)
	}
	k.server.Config.Handler = k.issuer.Handler()
	k.server.Start()
	t.Cleanup(k.server.Close)
	k.workloads, err = identity.NewWorkloads(identity.WorkloadConfig{Issuer: address, Resource: resource, Scope: "tools:read", Algorithms: []string{"ES256"}}, k.directory, k.clock.time)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (k *tokens) mint(client, audience string, o issuer.MintOptions) string {
	k.t.Helper()
	token, err := k.issuer.MintAccessToken(client, audience, o)
	if err != nil {
		k.t.Fatal(err)
	}
	return token
}

func (k *tokens) good() string {
	return k.mint(issuer.ReaderClientID, resource, issuer.MintOptions{})
}

func (k *tokens) check(token string, want error) {
	k.t.Helper()
	caller, err := k.workloads.Authenticate(k.t.Context(), token)
	if !errors.Is(err, want) || (want != nil && caller.AgentID != uuid.Nil()) {
		k.t.Errorf("got %v for %v, want %v", err, caller, want)
	}
}

func TestAccessToken(t *testing.T) {
	k := newTokens(t)
	caller, err := k.workloads.Authenticate(t.Context(), k.good())
	if err != nil || caller.AgentID != k.directory.binding.AgentID || caller.CredentialID != k.directory.binding.ID || caller.Epoch != 3 || !caller.Active {
		t.Fatalf("caller %+v, %v", caller, err)
	}
	now := k.clock.time().Unix()
	claims := func(m map[string]any) issuer.MintOptions { return issuer.MintOptions{Claims: m} }
	k.check(k.mint(issuer.ReaderClientID, resource, claims(map[string]any{"aud": []string{"https://other.example", resource}})), nil)
	k.check(k.mint(issuer.ReaderClientID, resource, claims(map[string]any{"nbf": nil})), nil)
	k.check(k.mint(issuer.ReaderClientID, resource, issuer.MintOptions{Header: map[string]any{"typ": "application/AT+JWT"}}), nil)

	for name, x := range map[string]struct {
		client, audience string
		options          issuer.MintOptions
	}{
		"other audience":         {issuer.ReaderClientID, "https://aegis.example/other", issuer.MintOptions{}},
		"audience with slash":    {issuer.ReaderClientID, resource + "/", issuer.MintOptions{}},
		"no audience":            {issuer.ReaderClientID, resource, claims(map[string]any{"aud": nil})},
		"number as audience":     {issuer.ReaderClientID, resource, claims(map[string]any{"aud": 7})},
		"other issuer":           {issuer.ReaderClientID, resource, claims(map[string]any{"iss": "https://evil.example"})},
		"issuer with slash":      {issuer.ReaderClientID, resource, claims(map[string]any{"iss": k.server.URL + "/"})},
		"identity token type":    {issuer.ReaderClientID, resource, issuer.MintOptions{Header: map[string]any{"typ": "JWT"}}},
		"no type":                {issuer.ReaderClientID, resource, issuer.MintOptions{Header: map[string]any{"typ": nil}}},
		"no key ID":              {issuer.ReaderClientID, resource, issuer.MintOptions{Header: map[string]any{"kid": nil}}},
		"foreign key":            {issuer.ReaderClientID, resource, issuer.MintOptions{Key: issuer.ForeignKey}},
		"foreign key, known ID":  {issuer.ReaderClientID, resource, issuer.MintOptions{Key: issuer.ForeignKey, Header: map[string]any{"kid": k.issuer.KeyID()}}},
		"other algorithm":        {issuer.ReaderClientID, resource, issuer.MintOptions{Header: map[string]any{"alg": "ES384"}}},
		"critical extension":     {issuer.ReaderClientID, resource, issuer.MintOptions{Header: map[string]any{"crit": []string{"x"}, "x": 1}}},
		"expired":                {issuer.ReaderClientID, resource, claims(map[string]any{"iat": now - 700, "nbf": nil, "exp": now})},
		"longer than an hour":    {issuer.ReaderClientID, resource, claims(map[string]any{"exp": now + 3601})},
		"no expiry":              {issuer.ReaderClientID, resource, claims(map[string]any{"exp": nil})},
		"no issue time":          {issuer.ReaderClientID, resource, claims(map[string]any{"iat": nil})},
		"issued in the future":   {issuer.ReaderClientID, resource, claims(map[string]any{"iat": now + 120, "exp": now + 600})},
		"valid in the future":    {issuer.ReaderClientID, resource, claims(map[string]any{"nbf": now + 120})},
		"huge times":             {issuer.ReaderClientID, resource, claims(map[string]any{"iat": 1e300, "exp": 1e301})},
		"negative time":          {issuer.ReaderClientID, resource, claims(map[string]any{"iat": -1e300})},
		"text as time":           {issuer.ReaderClientID, resource, claims(map[string]any{"exp": "soon"})},
		"no subject":             {issuer.ReaderClientID, resource, claims(map[string]any{"sub": nil})},
		"no token ID":            {issuer.ReaderClientID, resource, claims(map[string]any{"jti": nil})},
		"no client":              {issuer.ReaderClientID, resource, claims(map[string]any{"client_id": nil})},
		"unbound client":         {issuer.StrangerClientID, resource, issuer.MintOptions{}},
		"unbound client, no use": {"somebody", resource, claims(map[string]any{"scope": nil})},
	} {
		t.Run(name, func(t *testing.T) {
			k := *k
			k.t = t
			k.check(k.mint(x.client, x.audience, x.options), identity.ErrUnauthenticated)
		})
	}

	for name, scope := range map[string]any{"no scope": nil, "other scope": "tools:write", "part of a scope": "tools:read:all xtools:read"} {
		t.Run(name, func(t *testing.T) {
			k := *k
			k.t = t
			k.check(k.mint(issuer.ReaderClientID, resource, claims(map[string]any{"scope": scope})), identity.ErrScope)
		})
	}

	part := strings.Split(k.good(), ".")
	encode := base64.RawURLEncoding.EncodeToString
	none := encode([]byte(`{"alg":"none","typ":"at+jwt","kid":"`+k.issuer.KeyID()+`"}`)) + "." + part[1] + "."
	for name, token := range map[string]string{
		"unsigned": none, "unsigned with signature": none + part[2], "no signature": part[0] + "." + part[1] + ".", "two parts": part[0] + "." + part[1],
		"empty": "", "local key": "aeg_agent_0123456789", "changed payload": part[0] + "." + encode([]byte(`{}`)) + "." + part[2],
		"JSON form": `{"protected":"` + part[0] + `","payload":"` + part[1] + `","signature":"` + part[2] + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			k := *k
			k.t = t
			k.check(token, identity.ErrUnauthenticated)
		})
	}
}

func TestBindingState(t *testing.T) {
	k := newTokens(t)
	token := k.good()
	k.check(token, nil)
	good := k.directory.binding
	k.directory.binding.Revoked = true
	k.check(token, identity.ErrUnauthenticated)
	k.directory.binding = good
	// The issuer's clock may be five seconds ahead, so a token counts as five
	// seconds older than it says.
	k.directory.binding.NotBefore = k.clock.time().Add(-5 * time.Second)
	k.check(token, nil)
	k.directory.binding.NotBefore = k.clock.time().Add(-5*time.Second + time.Millisecond)
	k.check(token, identity.ErrUnauthenticated)
	k.clock.add(time.Second)
	k.check(k.good(), nil)
	k.directory.err = ports.ErrUnavailable
	if _, err := k.workloads.Authenticate(t.Context(), token); !errors.Is(err, ports.ErrUnavailable) {
		t.Errorf("a failed lookup became %v", err)
	}
}

func TestSigningKeys(t *testing.T) {
	k := newTokens(t)
	// An unsigned guess must not reach the issuer.
	k.check(k.mint(issuer.ReaderClientID, "https://other.example", issuer.MintOptions{}), identity.ErrUnauthenticated)
	if n := k.issuer.JWKSFetches(); n != 0 {
		t.Fatalf("an unusable token caused %d fetches", n)
	}
	// Parallel first requests share one fetch.
	var group sync.WaitGroup
	for range 16 {
		token := k.good()
		group.Go(func() { k.check(token, nil) })
	}
	group.Wait()
	if n := k.issuer.JWKSFetches(); n != 1 {
		t.Fatalf("%d fetches for the first keys", n)
	}
	// An unknown key ID causes one fetch within the pause.
	for range 3 {
		k.check(k.mint(issuer.ReaderClientID, resource, issuer.MintOptions{Header: map[string]any{"kid": "unknown"}}), identity.ErrUnauthenticated)
	}
	if n := k.issuer.JWKSFetches(); n != 2 {
		t.Fatalf("%d fetches after unknown key IDs", n)
	}
	// A rotated key works after the pause, and the old one until it is retired.
	old := k.good()
	k.clock.add(31 * time.Second)
	if _, err := k.issuer.RotateKey(); err != nil {
		t.Fatal(err)
	}
	k.check(k.good(), nil)
	k.check(old, nil)
	k.issuer.RetireKeys()
	k.clock.add(5 * time.Minute)
	k.check(old, identity.ErrUnauthenticated)
	k.check(k.good(), nil)
}

func TestIssuerOutage(t *testing.T) {
	k := newTokens(t)
	k.check(k.good(), nil)
	if err := k.issuer.SetFailure(issuer.EndpointJWKS, 503, 100); err != nil {
		t.Fatal(err)
	}
	k.clock.add(4*time.Minute + 59*time.Second)
	k.check(k.good(), nil)
	k.clock.add(2 * time.Second)
	k.check(k.good(), identity.ErrUnverifiable)
	if err := k.issuer.SetFailure(issuer.EndpointJWKS, 0, 0); err != nil {
		t.Fatal(err)
	}
	k.check(k.good(), identity.ErrUnverifiable) // Attempts are spaced.
	k.clock.add(6 * time.Second)
	k.check(k.good(), nil)
	k.server.Close()
	k.clock.add(6 * time.Minute)
	k.check(k.good(), identity.ErrUnverifiable)
}

func TestWorkloadConfig(t *testing.T) {
	for name, c := range map[string]identity.WorkloadConfig{
		"no resource":   {Issuer: "https://login.example", Scope: "tools:read", Algorithms: []string{"ES256"}},
		"no scope":      {Issuer: "https://login.example", Resource: resource, Algorithms: []string{"ES256"}},
		"no algorithms": {Issuer: "https://login.example", Resource: resource, Scope: "tools:read"},
	} {
		if _, err := identity.NewWorkloads(c, &directory{}, time.Now); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
