package issuer

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/go-jose/go-jose/v4"
)

type signingKey struct {
	id      string
	private *ecdsa.PrivateKey
}

func newSigningKey() (signingKey, error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return signingKey{}, fmt.Errorf("issuer: generate key: %w", err)
	}
	k := signingKey{private: private}
	public := k.public()
	thumbprint, err := public.Thumbprint(crypto.SHA256)
	if err != nil {
		return signingKey{}, fmt.Errorf("issuer: key thumbprint: %w", err)
	}
	k.id = base64.RawURLEncoding.EncodeToString(thumbprint)
	return k, nil
}

func (k signingKey) public() jose.JSONWebKey {
	return jose.JSONWebKey{Key: &k.private.PublicKey, KeyID: k.id, Algorithm: string(jose.ES256), Use: "sig"}
}

// KeyID returns the ID of the current signing key.
func (i *Issuer) KeyID() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.current().id
}

func (i *Issuer) current() signingKey { return i.keys[len(i.keys)-1] }

// RotateKey starts signing with a new key and returns its ID. Earlier keys stay
// published until RetireKeys.
func (i *Issuer) RotateKey() (string, error) {
	next, err := newSigningKey()
	if err != nil {
		return "", err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	previous := i.current()
	i.previous = &previous
	i.keys = append(i.keys, next)
	return next.id, nil
}

// RetireKeys publishes only the current key from now on. PreviousKey can still
// sign, which shows whether a verifier honors the removal.
func (i *Issuer) RetireKeys() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.keys = []signingKey{i.current()}
}

// KeyChoice selects the signing key of a minted token.
type KeyChoice int

// Signing keys for MintOptions.
const (
	CurrentKey  KeyChoice = iota
	PreviousKey           // The key before the last RotateKey.
	ForeignKey            // A key that the issuer never publishes.
)

// MintOptions distorts a token. Header and Claims replace single members, and a
// nil value removes the member. A token whose alg header is "none" gets an
// empty signature. Every other token gets an ES256 signature, whatever its
// header says. To test a wrong signature under a known key ID, combine
// ForeignKey with Header{"kid": i.KeyID()}.
type MintOptions struct {
	Key    KeyChoice
	Header map[string]any
	Claims map[string]any
}

// MintAccessToken returns an RFC 9068 access token for a client and a resource.
// It checks neither value.
func (i *Issuer) MintAccessToken(clientID, resource string, o MintOptions) (string, error) {
	return i.mint("at+jwt", i.accessClaims(clientID, resource), o)
}

// MintIDToken returns an ID token for a subject and a client, as if the client
// had asked for the profile scope. It checks no value. An empty nonce is
// omitted.
func (i *Issuer) MintIDToken(subject, clientID, nonce string, o MintOptions) (string, error) {
	i.mu.Lock()
	p := Person{Subject: subject, Name: subject, AMR: []string{"pwd", "mfa"}}
	if known := i.person(subject); known != nil {
		p = *known
	}
	i.mu.Unlock()
	return i.mint("JWT", i.idClaims(p, clientID, nonce, "openid profile", i.now()), o)
}

// OverrideIDTokens distorts every ID token that the token endpoint issues from
// now on. Nil restores normal tokens. Use it to test a client's checks through
// the complete code flow.
func (i *Issuer) OverrideIDTokens(o *MintOptions) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if o == nil {
		i.idOverride = nil
		return
	}
	i.idOverride = &MintOptions{Key: o.Key, Header: maps.Clone(o.Header), Claims: maps.Clone(o.Claims)}
}

func (i *Issuer) accessClaims(clientID, resource string) map[string]any {
	now := i.now()
	return map[string]any{
		"iss": i.url, "sub": clientID, "client_id": clientID, "aud": resource,
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(i.accessTTL).Unix(),
		"jti": uuid.NewV4().String(), "scope": ScopeToolsRead,
	}
}

func (i *Issuer) idClaims(p Person, clientID, nonce, scope string, authTime time.Time) map[string]any {
	now := i.now()
	claims := map[string]any{
		"iss": i.url, "sub": p.Subject, "aud": clientID,
		"iat": now.Unix(), "exp": now.Add(i.idTokenTTL).Unix(), "auth_time": authTime.Unix(),
	}
	if slices.Contains(strings.Fields(scope), "profile") {
		claims["name"] = p.Name
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	if len(p.AMR) > 0 {
		claims["amr"] = p.AMR
	}
	return claims
}

// mint builds the compact serialization by hand because go-jose refuses to
// produce the inconsistent tokens that verifiers must reject.
func (i *Issuer) mint(tokenType string, claims map[string]any, o MintOptions) (string, error) {
	key, err := i.choose(o.Key)
	if err != nil {
		return "", err
	}
	header := map[string]any{"alg": string(jose.ES256), "kid": key.id, "typ": tokenType}
	override(header, o.Header)
	override(claims, o.Claims)
	headerJSON, err := json.Marshal(header, json.Deterministic(true))
	if err != nil {
		return "", fmt.Errorf("issuer: encode header: %w", err)
	}
	claimsJSON, err := json.Marshal(claims, json.Deterministic(true))
	if err != nil {
		return "", fmt.Errorf("issuer: encode claims: %w", err)
	}
	input := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	if header["alg"] == "none" {
		return input + ".", nil
	}
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key.private, digest[:])
	if err != nil {
		return "", fmt.Errorf("issuer: sign: %w", err)
	}
	var signature [64]byte
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(signature[:]), nil
}

func (i *Issuer) choose(choice KeyChoice) (signingKey, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	switch choice {
	case CurrentKey:
		return i.current(), nil
	case PreviousKey:
		if i.previous == nil {
			return signingKey{}, errors.New("issuer: no key was rotated yet")
		}
		return *i.previous, nil
	case ForeignKey:
		return i.foreign, nil
	default:
		return signingKey{}, errors.New("issuer: unknown key choice")
	}
}

func override(members, changes map[string]any) {
	for name, value := range changes {
		if value == nil {
			delete(members, name)
		} else {
			members[name] = value
		}
	}
}
