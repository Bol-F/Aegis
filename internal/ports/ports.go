// Package ports defines the narrow interfaces between business logic and the
// outside world. It depends only on model.
package ports

import (
	"context"
	"errors"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
)

var (
	// ErrNotFound means that no visible record matches.
	ErrNotFound = errors.New("not found")
	// ErrUnavailable means that storage could not complete the operation.
	// Nothing was committed.
	ErrUnavailable = errors.New("storage unavailable")
	// ErrSchema means that this binary and the database schema do not fit.
	ErrSchema = errors.New("incompatible schema")
	// ErrRemoved means that the owner removed these events from the ledger.
	ErrRemoved = errors.New("these events were removed after they were archived")
	// ErrTooSoon means that the last token of the agent is less than a minute old.
	ErrTooSoon = errors.New("a token was issued a moment ago")
	// ErrCommitUncertain means that the outcome of a commit is not known.
	ErrCommitUncertain = errors.New("commit outcome uncertain")
	// ErrBusy means that no storage connection became free in time.
	ErrBusy = errors.New("storage busy")
	// ErrStale means that the record changed since the caller read it.
	ErrStale = errors.New("stale record")
	// ErrConflict means that a uniqueness or state rule refused the change.
	ErrConflict = errors.New("conflict")
	// ErrReviewOpen means that the resource already has an open review.
	ErrReviewOpen = errors.New("review already open")
	// ErrWriteOpen means that an earlier write to the resource has no known
	// outcome.
	ErrWriteOpen = errors.New("earlier write unresolved")
)

// Tool is the immutable, reviewed description of one operation. It carries no
// way to reach a target.
type Tool struct {
	Name            string
	Title           string
	Description     string
	Effect          model.Effect
	MinimumDecision model.Decision
	// InputSchema and OutputSchema are JSON Schema documents.
	InputSchema  []byte
	OutputSchema []byte
	// Decode validates raw arguments. It returns a strict.Invalid error.
	Decode func(raw []byte) (model.Arguments, error)
	// Since is the tool set of the connector that introduced this tool. An
	// integration keeps the set that an operator applied, so a new tool gets the
	// next number and the others keep theirs.
	Since int
	// ResourceField is the required text argument that identifies the object. A
	// released tool never changes it, because old evidence is read with it.
	ResourceField string
	// OpenWorld says that an answer can hold what people outside the company
	// wrote. Clients of the MCP endpoint are told.
	OpenWorld bool
}

// Resource names the single object that the operation acts on.
func (t Tool) Resource(summary map[string]any) string {
	v, _ := summary[t.ResourceField].(string)
	return v
}

// Catalog lists the registered tools.
type Catalog interface {
	Tool(name string) (Tool, bool)
	Tools() []Tool
	// Offers lists the names of the tools of a connector. It is empty for one
	// that sends nothing or that this release does not have.
	Offers(connector string) []string
}

// LedgerTx is the evidence part of a transaction.
type LedgerTx interface {
	LockHead(ctx context.Context) (model.Head, error)
	AppendEvent(ctx context.Context, payload, tag []byte) error
}

// LedgerRecord is one signed event as stored.
type LedgerRecord struct {
	Payload []byte
	Tag     []byte
}

// AgentCredential is what authentication needs to know about a token.
type AgentCredential struct {
	ID        uuid.UUID
	AgentID   uuid.UUID
	AgentSlug string
	Active    bool // The agent is enabled.
	Digest    []byte
	Epoch     int
	ExpiresAt *time.Time
	Revoked   bool
}

// WorkloadBinding maps an OAuth client to an agent.
type WorkloadBinding struct {
	ID        uuid.UUID
	AgentID   uuid.UUID
	AgentSlug string
	Active    bool // The agent is enabled.
	Epoch     int
	// NotBefore refuses access tokens that were issued earlier.
	NotBefore time.Time
	Revoked   bool
}

// Agent is an agent's current authority-relevant state.
type Agent struct {
	ID      uuid.UUID
	Slug    string
	OwnerID uuid.UUID
	Active  bool
	Epoch   int
}

// Integration is the active revision of a registered integration. The target
// and credential fields are names. The process configuration maps them to
// addresses and files, so a database change cannot redirect a credential.
type Integration struct {
	ID              uuid.UUID
	Slug            string
	Revision        int
	Connector       string
	TargetRef       string
	ReadCredential  string
	WriteCredential string
	CatalogDigest   string
}

// Invocation is one authorized operation, sent at most once.
type Invocation struct {
	OperationID uuid.UUID
	Action      model.Action
}

// OutcomeStatus classifies what is known after contacting a target.
type OutcomeStatus int

const (
	// OutcomeUnknown means that an effect is possible but unconfirmed. It is
	// the zero value so that a forgotten status is never read as success.
	OutcomeUnknown OutcomeStatus = iota
	// OutcomeFailed means that the target confirmed no effect, or that the
	// request was never sent.
	OutcomeFailed
	// OutcomeSucceeded means that a validated response confirmed the result.
	OutcomeSucceeded
)

// Outcome is the result of an Invocation. Result holds only approved fields.
type Outcome struct {
	Status     OutcomeStatus
	Reason     model.Reason
	Result     map[string]any
	ReceiptRef string
}

// Connector contacts one approved target.
type Connector interface {
	Invoke(ctx context.Context, in Invocation) Outcome
}

// Connectors resolves the connector for an integration revision.
type Connectors interface {
	// Enabled reports whether the tool can be dispatched on this revision.
	Enabled(in Integration, tool string) bool
	// Lists reports whether the settings of the target include the object of a
	// request. It sends nothing.
	Lists(in Integration, tool string, args model.Arguments) bool
	For(in Integration) (Connector, error)
}

// EnforceTx is one admission or completion transaction. Methods must be called
// in lock order: configuration, call, approval, evidence head.
type EnforceTx interface {
	LedgerTx
	LockConfig(ctx context.Context) (model.Config, error)
	Agent(ctx context.Context, id uuid.UUID) (Agent, error)
	// CredentialUsable rechecks revocation, expiry and the agent behind a
	// credential using database time.
	CredentialUsable(ctx context.Context, id, agentID uuid.UUID) (bool, error)
	// RenewCredential replaces a credential by a new one of the same agent and
	// epoch. It returns ErrNotFound if that one cannot be renewed.
	RenewCredential(ctx context.Context, old, id uuid.UUID, keyID string, digest []byte) (expiresAt, until time.Time, err error)
	Integration(ctx context.Context, slug string) (Integration, error)
	Policy(ctx context.Context, revision int) (model.PolicyRevision, error)
	CallByRetryKey(ctx context.Context, agentID uuid.UUID, digest []byte) (model.Call, error)
	// Used counts the calls of an agent that took a place in a limit, up to the
	// given number for each window. Admissions of one agent then wait for each
	// other until the transaction ends.
	Used(ctx context.Context, agent, integration uuid.UUID, tool string, most map[model.Window]int) (map[model.Window]int, error)
	// InsertCall claims the retry key. It returns false if the key exists. For
	// a reservation it also returns the dispatch time.
	InsertCall(ctx context.Context, call model.Call) (inserted bool, dispatched *time.Time, err error)
	// OpenWork reports what already occupies a resource and an agent.
	OpenWork(ctx context.Context, integration uuid.UUID, resource string, agent uuid.UUID) (OpenWork, error)
	// InsertReview opens a review. An approval can be used for the second time,
	// which starts with the vote.
	InsertReview(ctx context.Context, id, call, owner uuid.UUID, binding []byte, decide, use time.Duration) (expiresAt time.Time, err error)
	// InsertNotice puts a new review into the outbox of notifications.
	InsertNotice(ctx context.Context, approval uuid.UUID) error
	// LockReview locks a call and its review and then reads both.
	LockReview(ctx context.Context, call uuid.UUID) (model.Call, Review, error)
	// EndReview consumes, expires or invalidates a review. It must run before
	// the matching call transition.
	EndReview(ctx context.Context, r Review, to model.ApprovalState) (bool, error)
	// Standing returns whether a person is active and which roles they hold.
	Standing(ctx context.Context, person uuid.UUID) (active bool, roles []string, err error)
	// Transition moves a call from one state to another and returns false if
	// the call was not in the expected state.
	Transition(ctx context.Context, id uuid.UUID, from, to model.CallState, reason model.Reason, receipt *string) (bool, error)
	// Reserve moves an approved call to its dispatch. The returned time tells
	// this reservation from any other of the same call. It is nil if the call
	// was not approved.
	Reserve(ctx context.Context, id uuid.UUID, reason model.Reason) (dispatched *time.Time, err error)
	// Withdraw ends the reservation that was made at the given time as failed.
	// It returns false if there is no such reservation. That of a reviewed call is
	// waited for if its transaction is still open. That of a new call is not
	// visible before the commit.
	Withdraw(ctx context.Context, id uuid.UUID, dispatched time.Time, reason model.Reason) (bool, error)
}

// EnforceStore is the storage used by the agent path.
type EnforceStore interface {
	AgentCredential(ctx context.Context, keyID string) (AgentCredential, error)
	CallForAgent(ctx context.Context, agentID, callID uuid.UUID) (model.Call, error)
	// StaleDispatches lists calls reserved longer ago than age.
	StaleDispatches(ctx context.Context, age time.Duration, limit int) ([]model.Call, error)
	// OpenReviews lists open reviews, soonest deadline first.
	OpenReviews(ctx context.Context, limit int) ([]Review, error)
	InTx(ctx context.Context, fn func(context.Context, EnforceTx) error) error
}
