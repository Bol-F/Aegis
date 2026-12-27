// Package model holds the value types shared by every Aegis package.
// It performs no I/O and imports no other project package.
package model

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"uuid"
)

// Decision is the policy verdict for one request.
type Decision string

const (
	Deny            Decision = "deny"
	Allow           Decision = "allow"
	RequireApproval Decision = "require_approval"
)

// Valid reports whether d is a known decision.
func (d Decision) Valid() bool {
	return d == Deny || d == Allow || d == RequireApproval
}

// Strictness orders decisions so that a floor can be compared. Higher is stricter.
// Unknown values are treated as the strictest.
func (d Decision) Strictness() int {
	switch d {
	case Allow:
		return 0
	case RequireApproval:
		return 1
	default:
		return 2
	}
}

// Effect tells whether an operation can change the target.
type Effect string

const (
	Read  Effect = "read"
	Write Effect = "write"
)

// CallState is the lifecycle position of a call. The allowed transitions are in
// docs/ARCHITECTURE.md and are also enforced by the database.
type CallState string

const (
	StateDenied      CallState = "denied"
	StateDispatching CallState = "dispatching"
	StateSucceeded   CallState = "succeeded"
	StateFailed      CallState = "failed"
	StateAbandoned   CallState = "abandoned"
	StateUnknown     CallState = "unknown"
	StatePending     CallState = "pending"
	StateApproved    CallState = "approved"
	StateRejected    CallState = "rejected"
	StateExpired     CallState = "expired"
	StateInvalidated CallState = "invalidated"
	StateReconciled  CallState = "reconciled"
)

// Valid reports whether s is a known state.
func (s CallState) Valid() bool {
	switch s {
	case StateDenied, StateDispatching, StateSucceeded, StateFailed, StateAbandoned, StateUnknown,
		StatePending, StateApproved, StateRejected, StateExpired, StateInvalidated, StateReconciled:
		return true
	}
	return false
}

// ApprovalState is the lifecycle position of a review.
type ApprovalState string

const (
	ApprovalPending     ApprovalState = "pending"
	ApprovalApproved    ApprovalState = "approved"
	ApprovalRejected    ApprovalState = "rejected"
	ApprovalConsumed    ApprovalState = "consumed"
	ApprovalExpired     ApprovalState = "expired"
	ApprovalInvalidated ApprovalState = "invalidated"
)

// Reason is a fixed code. It never contains caller input.
type Reason string

const (
	ReasonInvalidHost         Reason = "invalid_host"
	ReasonInvalidOrigin       Reason = "invalid_origin"
	ReasonBodyTooLarge        Reason = "body_too_large"
	ReasonUnsupportedMedia    Reason = "unsupported_media_type"
	ReasonUnauthenticated     Reason = "unauthenticated"
	ReasonForbidden           Reason = "forbidden"
	ReasonNotFound            Reason = "not_found"
	ReasonMethodNotAllowed    Reason = "method_not_allowed"
	ReasonRateLimited         Reason = "rate_limited"
	ReasonOverloaded          Reason = "overloaded"
	ReasonInvalidRequest      Reason = "invalid_request"
	ReasonAgentInactive       Reason = "agent_inactive"
	ReasonNotRenewable        Reason = "not_renewable"
	ReasonIdempotencyMismatch Reason = "idempotency_mismatch"
	ReasonRetryWindowElapsed  Reason = "retry_window_elapsed"
	ReasonNoGrant             Reason = "no_grant"
	ReasonBelowMinimum        Reason = "below_minimum_decision"
	ReasonStorageUnavailable  Reason = "storage_unavailable"
	ReasonPolicyUnavailable   Reason = "policy_unavailable"
	ReasonDispatchDisabled    Reason = "dispatch_disabled"
	ReasonDispatchFrozen      Reason = "dispatch_frozen"
	ReasonAwaitingCheckpoint  Reason = "awaiting_checkpoint"
	ReasonDispatchExpired     Reason = "dispatch_expired"
	ReasonCompleted           Reason = "completed"
	ReasonInProgress          Reason = "in_progress"
	ReasonTargetTimeout       Reason = "target_timeout"
	ReasonTargetUnavailable   Reason = "target_unavailable"
	ReasonTargetRejected      Reason = "target_rejected"
	ReasonTargetNotFound      Reason = "target_not_found"
	ReasonTargetConflict      Reason = "target_conflict"
	ReasonTargetInvalid       Reason = "target_response_invalid"
	ReasonOutcomeUnknown      Reason = "outcome_unknown"
	ReasonInterrupted         Reason = "interrupted"
	ReasonApprovalRequired    Reason = "approval_required"
	ReasonApprovalRejected    Reason = "approval_rejected"
	ReasonApprovalExpired     Reason = "approval_expired"
	ReasonApprovalInvalidated Reason = "approval_invalidated"
	ReasonApprovalMismatch    Reason = "approval_mismatch"
	ReasonReviewPending       Reason = "review_pending"
	ReasonTooManyPending      Reason = "too_many_pending"
	ReasonWriteUnresolved     Reason = "write_unresolved"
	ReasonEffectConfirmed     Reason = "effect_confirmed"
	ReasonNoEffect            Reason = "no_effect"
	ReasonReviewUnsupported   Reason = "review_unsupported"
	// ReasonConditionUnclear denies a request because a stricter rule could not
	// be evaluated for it.
	ReasonConditionUnclear Reason = "condition_unclear"
	// ReasonResourceNotListed denies a request for an object that the operator did
	// not list for the target. A policy allowed it.
	ReasonResourceNotListed Reason = "resource_not_listed"
	ReasonInternal          Reason = "internal"
)

// Window is a span of time over which a policy may limit calls.
type Window string

// The windows that a policy may name.
const (
	WindowMinute Window = "minute"
	WindowHour   Window = "hour"
)

// Length returns zero for a window that does not exist.
func (w Window) Length() time.Duration {
	switch w {
	case WindowMinute:
		return time.Minute
	case WindowHour:
		return time.Hour
	}
	return 0
}

// ReservedReasons may not be used by a policy rule, so a rule can never
// impersonate a system outcome.
func ReservedReasons() map[Reason]bool {
	out := map[Reason]bool{}
	for _, r := range []Reason{
		ReasonInvalidHost, ReasonInvalidOrigin, ReasonBodyTooLarge, ReasonUnsupportedMedia,
		ReasonUnauthenticated, ReasonForbidden, ReasonNotFound, ReasonMethodNotAllowed,
		ReasonRateLimited, ReasonOverloaded, ReasonInvalidRequest, ReasonAgentInactive,
		ReasonIdempotencyMismatch, ReasonRetryWindowElapsed, ReasonNoGrant, ReasonBelowMinimum,
		ReasonStorageUnavailable, ReasonPolicyUnavailable, ReasonDispatchDisabled,
		ReasonDispatchFrozen, ReasonAwaitingCheckpoint, ReasonDispatchExpired, ReasonCompleted,
		ReasonInProgress, ReasonTargetTimeout, ReasonTargetUnavailable, ReasonTargetRejected,
		ReasonTargetNotFound, ReasonTargetConflict, ReasonTargetInvalid, ReasonOutcomeUnknown,
		ReasonInterrupted, ReasonApprovalRequired, ReasonApprovalRejected,
		ReasonApprovalExpired, ReasonApprovalInvalidated, ReasonApprovalMismatch, ReasonReviewPending,
		ReasonTooManyPending, ReasonWriteUnresolved, ReasonEffectConfirmed, ReasonNoEffect, ReasonReviewUnsupported, ReasonConditionUnclear,
		ReasonResourceNotListed, ReasonNotRenewable, ReasonInternal,
	} {
		out[r] = true
	}
	return out
}

// Fields that an event of a review adds to the summary of its call. No argument
// may have one of these names, and there is room for one of them.
const (
	SummaryCause      = "cause"
	SummaryVoteReason = "vote_reason"
	MaxArguments      = 15
)

// Fields of a recovery. They name the position that the verifier confirmed last.
const (
	SummaryConfirmedSeq = "confirmed_seq"
	SummaryConfirmedTag = "confirmed_tag"
)

// Fields of a removal. They name the last event that is no longer stored.
const (
	SummaryRemovedSeq = "removed_through_seq"
	SummaryRemovedTag = "removed_through_tag"
)

// Arguments are validated, typed tool arguments. Implementations live with
// their connector. Both functions return the same, on every call: each argument
// of the request as it was sent, and what the connector adds of the input
// schema, for example a default. Aegis refuses any other request before a
// decision, and one with a value that CheckValues refuses. It cannot see whether
// the connector then sends the same.
type Arguments interface {
	// Fields returns what is hashed and bound to approvals.
	Fields() map[string]any
	// Summary returns what evidence and the reviewer get to see.
	Summary() map[string]any
}

// CheckValues allows only flat, bounded values. An event can hold them, because a
// text has no NUL, which the database refuses. A digest of them is exact,
// because JSON numbers are exact up to 2^53.
func CheckValues(m map[string]any) error {
	if len(m) > MaxArguments+1 {
		return errors.New("too many fields")
	}
	for name, v := range m {
		var n int64
		switch x := v.(type) {
		case string:
			if len(x) > 256 {
				return errors.New("field " + name + " is too long")
			}
			if strings.ContainsRune(x, 0) {
				return errors.New("field " + name + " has a NUL character")
			}
		case int:
			n = int64(x)
		case int64:
			n = x
		case bool, int32:
		default:
			return errors.New("field " + name + " has a type that is not allowed")
		}
		if n > 1<<53 || n < -(1<<53) {
			return errors.New("field " + name + " is out of range")
		}
	}
	return nil
}

// Action is one authorized-or-refused operation. Every value comes from
// configuration, verified credentials or strict validation.
type Action struct {
	TenantID            uuid.UUID
	AgentID             uuid.UUID
	IntegrationID       uuid.UUID
	IntegrationSlug     string
	IntegrationRevision int
	Tool                string
	Effect              Effect
	Args                Arguments
}

// Caller is an authenticated agent.
type Caller struct {
	AgentID      uuid.UUID
	AgentSlug    string
	CredentialID uuid.UUID
	Epoch        int
	// Active was true at authentication. Admission checks it again.
	Active bool
}

// Config is the tenant state that authorizes a request. It is only meaningful
// while the configuration lock is held.
type Config struct {
	Generation     int64
	ActiveRevision int
	BindingKeyID   string
	DatabaseTime   time.Time
	Assurance
}

// Assurance is what the independent verifier has established about the ledger.
type Assurance struct {
	// FrozenAt is set while a reported mismatch keeps dispatch closed.
	FrozenAt *time.Time
	// CheckpointSeq and CheckpointAt describe the newest confirmed position.
	CheckpointSeq int64
	CheckpointAt  *time.Time
	// Database identifies the running database, and At is its time.
	Database string
	At       time.Time
}

// PolicyRevision is one immutable publication.
type PolicyRevision struct {
	Revision    int
	Digest      string
	Content     []byte
	PublisherID *uuid.UUID
	PublishedAt time.Time
}

// RevisionLabel renders a policy revision for people.
func RevisionLabel(n int) string { return "p" + strconv.Itoa(n) }

// Call is the current projection of one accepted intent.
type Call struct {
	ID                  uuid.UUID
	AgentID             uuid.UUID
	CredentialID        uuid.UUID
	CredentialEpoch     int
	RetryDigest         []byte
	Fingerprint         []byte
	BindingKeyID        string
	Tool                string
	Effect              Effect
	Resource            string
	Summary             map[string]any
	IntegrationID       uuid.UUID
	IntegrationSlug     string
	IntegrationRevision int
	PolicyRevision      int
	PolicyDigest        string
	Generation          int64
	State               CallState
	Decision            Decision
	Reason              Reason
	MatchedRules        []string
	RequestID           uuid.UUID
	CreatedAt           time.Time
	DispatchedAt        *time.Time
	CompletedAt         *time.Time
	ReceiptRef          *string
	ApprovalID          *uuid.UUID
	ApprovalExpiresAt   *time.Time
	// Overdue means that an open review has passed its deadline. The database
	// computed it when the row was read. The stored state may follow later.
	Overdue bool
}

// Effective is the state that counts now. A slow sweep cannot make an overdue
// review look open.
func (c Call) Effective() Call {
	if c.Overdue && (c.State == StatePending || c.State == StateApproved) {
		c.State, c.Reason = StateExpired, ReasonApprovalExpired
	}
	return c
}

// Event describes the call as it is now. The caller adds the actor.
func (c Call) Event(kind string) Event {
	return Event{
		Kind: kind, CallID: &c.ID, AgentID: &c.AgentID, Tool: &c.Tool,
		IntegrationID: &c.IntegrationID, IntegrationRevision: &c.IntegrationRevision,
		PolicyRevision: &c.PolicyRevision, PolicyDigest: &c.PolicyDigest, MatchedRules: c.MatchedRules,
		Decision: &c.Decision, State: &c.State, Reason: &c.Reason, SafeSummary: c.Summary, ApprovalID: c.ApprovalID,
	}
}

// Actor types recorded in evidence.
const (
	ActorAgent    = "agent"
	ActorPerson   = "person"
	ActorOffline  = "offline_operator"
	ActorSystem   = "system"
	ActorVerifier = "verifier"
)

// Event kinds.
const (
	KindBootstrapped        = "system.bootstrapped"
	KindMigrated            = "schema.migrated"
	KindAgentCreated        = "agent.created"
	KindAgentDisabled       = "agent.disabled"
	KindAgentEnabled        = "agent.enabled"
	KindAgentRotated        = "agent.rotated"
	KindAgentRenewed        = "agent.renewed"
	KindAgentOwnerChanged   = "agent.owner_changed"
	KindMembershipChanged   = "membership.changed"
	KindIntegrationChanged  = "integration.changed"
	KindWorkloadBound       = "workload.bound"
	KindPolicyPublished     = "policy.published"
	KindSessionOpened       = "session.opened"
	KindSessionClosed       = "session.closed"
	KindRequestRejected     = "request.rejected"
	KindCallDenied          = "call.denied"
	KindCallPermitted       = "call.permitted"
	KindCallSucceeded       = "call.succeeded"
	KindCallFailed          = "call.failed"
	KindCallAbandoned       = "call.abandoned"
	KindCallUnknown         = "call.unknown"
	KindCallReconciled      = "call.reconciled"
	KindApprovalRequested   = "approval.requested"
	KindApprovalGranted     = "approval.granted"
	KindApprovalRejected    = "approval.rejected"
	KindApprovalExpired     = "approval.expired"
	KindApprovalInvalidated = "approval.invalidated"
	KindApprovalConsumed    = "approval.consumed"
	KindDispatchFrozen      = "dispatch.frozen"
	KindDispatchUnfrozen    = "dispatch.unfrozen"
	KindAuditKeyRotated     = "audit.key_rotated"
	// KindLedgerRecovered is the first event after a restore from a backup.
	KindLedgerRecovered = "ledger.recovered"
	// KindLedgerRepaired names an event whose signed original was put back.
	KindLedgerRepaired = "ledger.repaired"
	// KindLedgerTrimmed says that the owner removed the oldest events after they
	// were archived. The ledger starts after the event that it names.
	KindLedgerTrimmed = "ledger.trimmed"
	// KindBindingKeyRotated marks where digests of requests and identities stop
	// being comparable with later ones.
	KindBindingKeyRotated = "binding.key_rotated"
)

// TimeFormat is UTC with exactly six fractional digits, so stored times also
// sort as text.
const TimeFormat = "2006-01-02T15:04:05.000000Z"

// EventSchema names the persisted ledger format. It also fixes the signature
// algorithm to Ed25519.
const EventSchema = "aegis.event.v1"

// MaxEvent bounds a stored event in bytes. The database enforces the same
// limit, so a larger one proves that something other than Aegis wrote it.
const MaxEvent = 32 << 10

// Event is one evidence record before it is sequenced and signed.
type Event struct {
	EventID             uuid.UUID
	RequestID           *uuid.UUID
	ActorType           string
	ActorID             *string
	CredentialID        *uuid.UUID
	Kind                string
	CallID              *uuid.UUID
	AgentID             *uuid.UUID
	Tool                *string
	IntegrationID       *uuid.UUID
	IntegrationRevision *int
	PolicyRevision      *int
	PolicyDigest        *string
	MatchedRules        []string
	Decision            *Decision
	State               *CallState
	Reason              *Reason
	SafeSummary         map[string]any
	SignalCodes         []string
	ApprovalID          *uuid.UUID
	ReceiptRef          *string
}

// Head is the last position of a tenant's evidence chain.
type Head struct {
	Seq   int64
	Tag   []byte
	KeyID string
	// Now is database time, read while the head lock is held.
	Now time.Time
}

// Ptr returns a pointer to v.
func Ptr[T any](v T) *T { return &v }
