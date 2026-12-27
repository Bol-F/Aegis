package ports

import (
	"context"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
)

// Person is a human principal with active roles.
type Person struct {
	ID          uuid.UUID
	Slug        string
	DisplayName string
	Active      bool
	Roles       []string
}

// ReaderCredential is the demo sign-in token of a person.
type ReaderCredential struct {
	ID       uuid.UUID
	PersonID uuid.UUID
	Digest   []byte
	Usable   bool
}

// Session is one server-side browser session.
type Session struct {
	ID        uuid.UUID
	PersonID  uuid.UUID
	ExpiresAt time.Time
	// MFA is set when the provider confirmed a second factor at sign-in.
	MFA bool
}

// EventFilter selects ledger rows. After and Before are mutually exclusive.
type EventFilter struct {
	After, Before *int64
	Limit         int
	From, To      *time.Time
	Agent         string
	Tool          string
	CallID        *uuid.UUID
	Decision      string
	// OwnedBy limits results to calls of agents owned by this person.
	OwnedBy *uuid.UUID
}

// EventPage holds signed payloads as stored. Items follow the documented order.
type EventPage struct {
	Items []StoredEvent
	// Examined is the highest sequence considered, even if filtered out.
	Examined int64
	// NextBefore continues toward older events. A page can be empty and still
	// have more, because one page examines a bounded number of events.
	NextBefore *int64
	HasMore    bool
}

// StoredEvent is one ledger row with the labels needed to display it.
type StoredEvent struct {
	Seq        int64
	Payload    []byte
	Tag        []byte
	ActorLabel *string
	AgentLabel *string
}

// CallFilter selects calls by their state now.
type CallFilter struct {
	State  model.CallState
	Oldest bool
	Limit  int
	After  *CallCursor
	// OwnedBy limits results to calls of agents owned by this person.
	OwnedBy *uuid.UUID
}

// CallCursor is a position in a list of calls.
type CallCursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// CallPage is one page of calls.
type CallPage struct {
	Items []CallRecord
	// End is set if the page stopped there although it may hold fewer calls
	// than the limit. Later calls were not examined.
	End *CallCursor
}

// CallRecord is the management view of a call.
type CallRecord struct {
	ID, RequestID uuid.UUID
	// CredentialID names the token or the client binding of the call.
	CredentialID        uuid.UUID
	AgentID, OwnerID    uuid.UUID
	Agent, Owner        string
	Tool, Effect        string
	Resource            string
	Integration         string
	IntegrationID       uuid.UUID
	IntegrationRevision int
	PolicyRevision      int
	State               string
	Decision            string
	Reason              string
	MatchedRules        []string
	SafeSummary         map[string]any
	CreatedAt           time.Time
	CompletedAt         *time.Time
	DispatchedAt        *time.Time
	ReceiptRef          *string
	ApprovalID          *uuid.UUID
	// Overdue means that the review has run out and the sweep has not stored it.
	Overdue bool
	// Workload means that the client called over MCP, which cannot wait for a
	// review.
	Workload bool
}

// Current returns the state that counts now and its reason.
func (c CallRecord) Current() (state, reason string) {
	if c.Overdue {
		return string(model.StateExpired), string(model.ReasonApprovalExpired)
	}
	return c.State, c.Reason
}

// Access is a tool that an agent may ask for at an integration.
type Access struct {
	Agent, Integration uuid.UUID
	Tool               string
}

// RecentCall is a stored call with what a limit counted before it.
type RecentCall struct {
	CallRecord
	Used map[model.Window]int
}

// SessionTx changes sessions together with their evidence.
type SessionTx interface {
	LedgerTx
	// LockConfig waits for a running change of people and holds off the next
	// one. It comes before anything else in the transaction.
	LockConfig(ctx context.Context) (model.Config, error)
	Person(ctx context.Context, id uuid.UUID) (Person, error)
	PersonBySubject(ctx context.Context, issuer, subject string) (Person, error)
	InsertSession(ctx context.Context, id, person uuid.UUID, credential *uuid.UUID, mfa bool, digest []byte, lifetime time.Duration) (expiresAt time.Time, err error)
	RevokeSession(ctx context.Context, id uuid.UUID) (bool, error)
}

// SessionStore is the storage used for sign-in.
type SessionStore interface {
	ReaderCredential(ctx context.Context, keyID string) (ReaderCredential, error)
	// LiveSession finds a session within its idle and absolute limits and
	// refreshes its idle timer if a person was active.
	LiveSession(ctx context.Context, digest []byte, idle time.Duration, active bool) (Session, error)
	Person(ctx context.Context, id uuid.UUID) (Person, error)
	// PersonBySubject resolves a provider identity.
	PersonBySubject(ctx context.Context, issuer, subject string) (Person, error)
	InSessionTx(ctx context.Context, fn func(context.Context, SessionTx) error) error
}

// Investigation is the read-only evidence view.
type Investigation interface {
	Events(ctx context.Context, f EventFilter) (EventPage, error)
	Call(ctx context.Context, id uuid.UUID) (CallRecord, error)
	// Calls returns up to Limit calls.
	Calls(ctx context.Context, f CallFilter) (CallPage, error)
	// RecentCalls returns the newest calls of each kind of access, newest first.
	// It looks for them only among the newest calls of the agent. older says
	// where calls may be left that it did not return. Only calls of a counted
	// access come with a count.
	RecentCalls(ctx context.Context, of []Access, counted map[Access]bool, each, within int) (found []RecentCall, older []bool, err error)
	TenantLabel(ctx context.Context) (string, error)
}
