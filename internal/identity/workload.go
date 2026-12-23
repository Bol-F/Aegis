package identity

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

var (
	// ErrScope means that a valid token does not cover the operation.
	ErrScope = errors.New("insufficient scope")
	// ErrUnverifiable means that the signing keys are not available. It says
	// nothing about the token.
	ErrUnverifiable = errors.New("signing keys unavailable")
)

const (
	// maxAccessLifetime bounds how long a stolen token can work.
	maxAccessLifetime = time.Hour
	// clockLeeway tolerates an issuer clock that runs slightly ahead. After a
	// rotation it also delays the first accepted token by as much, because a
	// token from a fast clock would otherwise look newer than the rotation.
	clockLeeway = 5 * time.Second
)

// WorkloadConfig describes the authorization server whose access tokens this
// resource accepts.
type WorkloadConfig struct {
	Issuer string
	// Resource is the exact audience of accepted tokens.
	Resource string
	Scope    string
	// Algorithms are the only accepted signatures.
	Algorithms []string
	HTTP       HTTPConfig
}

// WorkloadDirectory finds the agent behind an OAuth client.
type WorkloadDirectory interface {
	WorkloadBinding(ctx context.Context, issuer, clientID string) (ports.WorkloadBinding, error)
}

// Workloads authenticates RFC 9068 access tokens.
type Workloads struct {
	cfg        WorkloadConfig
	algorithms []jose.SignatureAlgorithm
	keys       *keySet
	directory  WorkloadDirectory
	now        func() time.Time
}

// NewWorkloads validates the configuration. Keys are loaded on first use, so an
// unavailable issuer cannot keep the gateway from starting.
func NewWorkloads(cfg WorkloadConfig, d WorkloadDirectory, now func() time.Time) (*Workloads, error) {
	if cfg.Resource == "" || cfg.Scope == "" || len(cfg.Algorithms) == 0 {
		return nil, errors.New("access tokens need a resource, a scope and pinned algorithms")
	}
	client, err := issuerClient(cfg.Issuer, cfg.HTTP)
	if err != nil {
		return nil, err
	}
	w := &Workloads{cfg: cfg, directory: d, now: now, keys: &keySet{client: client, issuer: cfg.Issuer, now: now}}
	for _, a := range cfg.Algorithms {
		w.algorithms = append(w.algorithms, jose.SignatureAlgorithm(a))
	}
	return w, nil
}

// audience is a string or a list of strings.
type audience []string

func (a *audience) UnmarshalJSON(data []byte) error {
	if jsontext.Value(data).Kind() == '"' {
		*a = make(audience, 1)
		return json.Unmarshal(data, &(*a)[0])
	}
	return json.Unmarshal(data, (*[]string)(a))
}

type accessClaims struct {
	Issuer    string   `json:"iss"`
	Subject   string   `json:"sub"`
	Audience  audience `json:"aud"`
	ClientID  string   `json:"client_id"`
	ID        string   `json:"jti"`
	Scope     string   `json:"scope"`
	IssuedAt  *float64 `json:"iat"`
	Expires   *float64 `json:"exp"`
	NotBefore *float64 `json:"nbf"`
}

func instant(seconds float64) time.Time { return time.UnixMilli(int64(seconds * 1000)) }

// current checks every claim that needs neither a key nor the database.
func (w *Workloads) current(c accessClaims) bool {
	if c.Issuer != w.cfg.Issuer || !slices.Contains(c.Audience, w.cfg.Resource) || c.Subject == "" || c.ID == "" || c.ClientID == "" || len(c.ClientID) > 255 {
		return false
	}
	// Reject numbers that a time cannot hold before converting them.
	for _, v := range []*float64{c.IssuedAt, c.Expires} {
		if v == nil || *v < 0 || *v > 1<<40 {
			return false
		}
	}
	now, issued, expires := w.now(), instant(*c.IssuedAt), instant(*c.Expires)
	return now.Before(expires) && !issued.After(now.Add(clockLeeway)) && expires.Sub(issued) <= maxAccessLifetime &&
		(c.NotBefore == nil || (*c.NotBefore <= 1<<40 && !instant(*c.NotBefore).After(now.Add(clockLeeway))))
}

// Authenticate verifies an access token and finds its agent. Everything that
// can be checked without a key comes first, so an unsigned guess cannot make
// Aegis contact the issuer.
func (w *Workloads) Authenticate(ctx context.Context, bearer string) (model.Caller, error) {
	none := model.Caller{}
	token, err := jose.ParseSignedCompact(bearer, w.algorithms)
	if err != nil || len(token.Signatures) != 1 {
		return none, ErrUnauthenticated
	}
	header := token.Signatures[0].Protected
	kind, _ := header.ExtraHeaders[jose.HeaderType].(string)
	if kind = strings.ToLower(kind); kind != "at+jwt" && kind != "application/at+jwt" || header.KeyID == "" {
		return none, ErrUnauthenticated
	}
	var claims accessClaims
	if err := json.Unmarshal(token.UnsafePayloadWithoutVerification(), &claims); err != nil || !w.current(claims) {
		return none, ErrUnauthenticated
	}
	key, err := w.keys.find(ctx, header.KeyID, header.Algorithm)
	if err != nil {
		return none, err
	}
	if _, err := token.Verify(key); err != nil {
		return none, ErrUnauthenticated
	}
	b, err := w.directory.WorkloadBinding(ctx, claims.Issuer, claims.ClientID)
	if errors.Is(err, ports.ErrNotFound) {
		return none, ErrUnauthenticated
	}
	if err != nil {
		return none, err
	}
	if b.Revoked || instant(*claims.IssuedAt).Add(-clockLeeway).Before(b.NotBefore) {
		return none, ErrUnauthenticated
	}
	if !slices.Contains(strings.Fields(claims.Scope), w.cfg.Scope) {
		return none, ErrScope
	}
	return model.Caller{AgentID: b.AgentID, AgentSlug: b.AgentSlug, CredentialID: b.ID, Epoch: b.Epoch, Active: b.Active}, nil
}

// sameScheme keeps a secure issuer from pointing to an insecure address.
func sameScheme(issuer, target string) bool {
	a, errA := url.Parse(issuer)
	b, errB := url.Parse(target)
	return errA == nil && errB == nil && b.Host != "" && b.User == nil && (b.Scheme == "https" || (b.Scheme == "http" && a.Scheme == "http"))
}
