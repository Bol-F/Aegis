package identity

import (
	"context"
	"errors"
	"time"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// ErrUnauthenticated covers every credential failure. Callers must not learn
// which check failed.
var ErrUnauthenticated = errors.New("unauthenticated")

// AgentDirectory finds agent credentials.
type AgentDirectory interface {
	AgentCredential(ctx context.Context, keyID string) (ports.AgentCredential, error)
}

// Agents authenticates REST agent tokens.
type Agents struct {
	directory AgentDirectory
	now       func() time.Time
}

// NewAgents returns an authenticator.
func NewAgents(d AgentDirectory, now func() time.Time) *Agents {
	return &Agents{directory: d, now: now}
}

// Authenticate verifies a bearer token. Revocation, expiry and epoch are
// checked again under the configuration lock before any decision.
func (a *Agents) Authenticate(ctx context.Context, bearer string) (model.Caller, error) {
	token, ok := ParseToken(AgentPrefix, bearer)
	if !ok {
		return model.Caller{}, ErrUnauthenticated
	}
	c, err := a.directory.AgentCredential(ctx, token.KeyID)
	if errors.Is(err, ports.ErrNotFound) {
		return model.Caller{}, ErrUnauthenticated
	}
	if err != nil {
		return model.Caller{}, err
	}
	if !sameDigest(c.Digest, token.Digest) || c.Revoked || (c.ExpiresAt != nil && !a.now().Before(*c.ExpiresAt)) {
		return model.Caller{}, ErrUnauthenticated
	}
	return model.Caller{AgentID: c.AgentID, AgentSlug: c.AgentSlug, CredentialID: c.ID, Epoch: c.Epoch, Active: c.Active}, nil
}
