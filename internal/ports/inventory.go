package ports

import (
	"context"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
)

// AgentRecord is the management view of an agent.
type AgentRecord struct {
	ID          uuid.UUID
	Slug        string
	Active      bool
	OwnerID     uuid.UUID
	Owner       string
	Epoch       int
	Version     int
	CreatedAt   time.Time
	LastCallAt  *time.Time
	Credentials []CredentialRecord
}

// CredentialRecord describes a credential without anything secret.
type CredentialRecord struct {
	ID        uuid.UUID
	AgentID   uuid.UUID
	Kind      string // rest_token or mcp_client
	Hint      string
	ExpiresAt *time.Time
	// RenewableUntil is nil if only an operator can replace the token.
	RenewableUntil *time.Time
	State          string // active, expired or revoked
}

// IntegrationRecord is the active revision of an integration with its label.
type IntegrationRecord struct {
	Integration
	TargetLabel string
}

// PolicyRecord is one publication with its publisher's name.
type PolicyRecord struct {
	model.PolicyRevision
	Publisher string
	RuleCount int
}

// Inventory reads configuration for people.
type Inventory interface {
	Agents(ctx context.Context, ownedBy *uuid.UUID) ([]AgentRecord, error)
	Agent(ctx context.Context, id uuid.UUID) (AgentRecord, error)
	People(ctx context.Context) ([]Person, error)
	Integrations(ctx context.Context) ([]IntegrationRecord, error)
	Policies(ctx context.Context) (active int, items []PolicyRecord, err error)
	PolicyByRevision(ctx context.Context, revision int) (PolicyRecord, error)
	CallCounts(ctx context.Context) (map[model.CallState]int, error)
	LedgerEnd(ctx context.Context) (seq int64, at *string, err error)
}

// ConfigTx changes configuration. LockConfig must be called first.
type ConfigTx interface {
	LedgerTx
	// LockConfig takes the exclusive configuration lock and advances the
	// generation.
	LockConfig(ctx context.Context) (model.Config, error)
	// Standing returns whether a person is active and which roles they hold. A
	// person whose session has ended is not active.
	Standing(ctx context.Context, person, session uuid.UUID) (active bool, roles []string, err error)
	AgentVersion(ctx context.Context, id uuid.UUID) (Agent, int, error)
	InsertAgent(ctx context.Context, id uuid.UUID, slug string, owner uuid.UUID) error
	// UpdateAgent stores status, owner and epoch and advances the version.
	UpdateAgent(ctx context.Context, a Agent) error
	// InsertAgentCredential issues a token. If the agent may renew it, no later one
	// is valid after the renewable time.
	InsertAgentCredential(ctx context.Context, id, agent uuid.UUID, epoch int, keyID string, digest []byte, lifetime, renewable time.Duration) (expiresAt time.Time, err error)
	ActivePerson(ctx context.Context, id uuid.UUID) (bool, error)
	References(ctx context.Context) (agents, integrations []uuid.UUID, err error)
	InsertPolicy(ctx context.Context, p model.PolicyRevision, id, schema string, rules int) error
}

// ConfigStore runs configuration changes.
type ConfigStore interface {
	InConfigTx(ctx context.Context, fn func(context.Context, ConfigTx) error) error
}

// ConnectorStatus tells the inventory page what the process can use. It holds
// no address and no secret.
type ConnectorStatus struct {
	DispatchEnabled bool
	ReadCredential  string // configured, missing or not_required
	WriteCredential string
	ToolSet         ToolSet
	Tools           []ToolStatus
}

// ToolStatus is one tool that belongs to an integration.
type ToolStatus struct {
	Tool
	DispatchEnabled bool
}

// ToolSet compares the tools that an operator applied to an integration with
// the tools of this release.
type ToolSet string

// Tool sets.
const (
	ToolSetCurrent ToolSet = "current"
	// ToolSetOlder lacks the newest tools. The others work.
	ToolSetOlder ToolSet = "older"
	// ToolSetUnknown has a tool that differs from this release, so nothing is
	// dispatched.
	ToolSetUnknown ToolSet = "unknown"
	// ToolSetNone belongs to a connector without tools.
	ToolSetNone ToolSet = "none"
)

// Outdated reports whether an operator should apply the integration again.
func (s ToolSet) Outdated() bool { return s == ToolSetOlder || s == ToolSetUnknown }
