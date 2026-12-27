package ports

import (
	"context"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
)

// Review is a stored approval with the configuration it depends on.
type Review struct {
	ID, CallID uuid.UUID
	State      model.ApprovalState
	Version    int
	// Binding is the keyed digest of everything the grant covers.
	Binding []byte
	// ExpiresAt is the deadline that runs now. An approval starts a new one.
	CreatedAt, ExpiresAt time.Time
	// Overdue was computed by the database when the row was read.
	Overdue    bool
	ReviewerID *uuid.UUID
	VoteReason *string
	VotedAt    *time.Time
	// VoteStands is false once the voter lost and regained the right to vote.
	VoteStands bool
	// PublisherID published the policy revision that asked for the review.
	PublisherID *uuid.UUID
	// Bound is the configuration at request time and Current the one now.
	Bound, Current Basis
}

// Basis is the configuration that a review relies on.
type Basis struct {
	// AgentActive is false if the agent was disabled at any time since the
	// request, even if it is active again.
	AgentActive         bool
	Epoch               int
	OwnerID             uuid.UUID
	PolicyRevision      int
	IntegrationRevision int
}

// OpenWork is what already occupies a resource and an agent.
type OpenWork struct {
	// Write is true if an earlier write to the resource has no known outcome.
	Write bool
	// Review is the call whose review is open for the resource.
	Review *uuid.UUID
	// Reviews counts the agent's open reviews.
	Reviews int
}

// ReviewRecord is the management view of a review.
type ReviewRecord struct {
	Review
	Agent, Owner string
	Tool         string
	Resource     string
	CallState    model.CallState
	CallReason   model.Reason
	Integration  Integration
	TargetLabel  string
	MatchedRules []string
	Facts        map[string]any
	Reviewer     *string
}

// Checkpoint is one report of the independent verifier.
type Checkpoint struct {
	Seq        int64
	Tag        []byte
	Verified   bool
	Verifier   string
	ReportedAt time.Time
}

// LedgerAssurance is the management view of independent verification.
type LedgerAssurance struct {
	model.Assurance
	FrozenReason *string
	// Mismatch is true if the newest report found a mismatch.
	Mismatch bool
	// ReportedAt is the time of the newest report. Stale means that it is old.
	ReportedAt *time.Time
	Stale      bool
}

// LedgerPage is one consistent range of the ledger.
type LedgerPage struct {
	// Head is the newest sequence and Now the database time of the read.
	Head int64
	Now  time.Time
	// After is the position before the range. It lies behind the one that was
	// asked for if a read from the start finds that events were removed.
	After int64
	// Previous is the tag before the range. It is nil at the start of the
	// ledger and if no such event exists.
	Previous []byte
	Records  []LedgerRecord
}

// ReviewStore reads reviews and verification state for people.
type ReviewStore interface {
	// Reviews lists open or decided reviews. Open ones come soonest deadline
	// first, decided ones newest first.
	Reviews(ctx context.Context, open bool, limit int) ([]ReviewRecord, error)
	Review(ctx context.Context, id uuid.UUID) (ReviewRecord, error)
	Assurance(ctx context.Context) (LedgerAssurance, error)
	LedgerPage(ctx context.Context, after int64, limit int) (LedgerPage, error)
	// Removed is the time of the newest event that the owner removed, or nil.
	Removed(ctx context.Context) (*time.Time, error)
	// DatabaseSize is in bytes.
	DatabaseSize(ctx context.Context) (int64, error)
	InReviewTx(ctx context.Context, fn func(context.Context, ReviewTx) error) error
}

// ReviewTx records decisions of people and reports of the verifier. It cannot
// start a dispatch.
type ReviewTx interface {
	LedgerTx
	// LockConfig takes the shared configuration lock.
	LockConfig(ctx context.Context) (model.Config, error)
	// LockReview locks the call and the review and then reads both.
	LockReview(ctx context.Context, id uuid.UUID) (model.Call, Review, error)
	LockCall(ctx context.Context, id uuid.UUID) (model.Call, error)
	// Standing works like ConfigTx.Standing.
	Standing(ctx context.Context, person, session uuid.UUID) (active bool, roles []string, err error)
	Vote(ctx context.Context, r Review, reviewer uuid.UUID, to model.ApprovalState, reason string, callState model.CallState, callReason model.Reason) (bool, error)
	Reconcile(ctx context.Context, call uuid.UUID, reason model.Reason) (bool, error)
	// InsertCheckpoint stores a report. It returns false for a confirmed
	// position that differs from the stored event.
	InsertCheckpoint(ctx context.Context, c Checkpoint) (bool, error)
	// Freeze closes dispatch. It returns false if it was closed already.
	Freeze(ctx context.Context, reason string) (bool, error)
}
