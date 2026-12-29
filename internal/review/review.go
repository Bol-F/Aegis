// Package review holds the rules of a human review. It decides who may vote,
// what an approval is bound to and when it stops being usable. It performs no
// I/O.
package review

import (
	"crypto/hmac"
	"crypto/sha256"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

// MaxPerAgent bounds how many reviews one agent can keep open.
const MaxPerAgent = 5

// Times are the deadlines of a review. The database has the same bounds.
type Times struct {
	// Decide is how long people have to decide.
	Decide time.Duration
	// Use is how long the agent can use an approval, from the vote on.
	Use time.Duration
}

// Bounds of the times. An approval that stays open for long is a standing
// permission, so its bound is lower.
const (
	MinTime   = time.Minute
	MaxDecide = 8 * time.Hour
	MaxUse    = time.Hour
)

// Valid reports whether both times are within their bounds.
func (t Times) Valid() bool {
	return t.Decide >= MinTime && t.Decide <= MaxDecide && t.Use >= MinTime && t.Use <= MaxUse
}

// Cause says why an open review can no longer be used.
type Cause string

const (
	Overdue            Cause = "overdue"
	AgentChanged       Cause = "agent_changed"
	OwnerChanged       Cause = "owner_changed"
	PolicyChanged      Cause = "policy_changed"
	IntegrationChanged Cause = "integration_changed"
	ReviewerChanged    Cause = "reviewer_changed"
	BindingChanged     Cause = "binding_changed"
	// Unconfirmed is a vote from before the process or the database started. A
	// restored copy can show a used grant as unused.
	Unconfirmed Cause = "unconfirmed"
	// Restored is a review in a restored copy. Its grant may have been used after
	// the copy was made.
	Restored Cause = "restored"
	// ResourceNotListed means that the operator took the object off the list of
	// the target.
	ResourceNotListed Cause = "resource_not_listed"
)

// Lapse returns why an open review can no longer be used, or an empty Cause.
func Lapse(r ports.Review) Cause {
	switch {
	case r.Overdue:
		return Overdue
	case !r.Current.AgentActive || r.Current.Epoch != r.Bound.Epoch:
		return AgentChanged
	case r.Current.OwnerID != r.Bound.OwnerID:
		return OwnerChanged
	case r.Current.PolicyRevision != r.Bound.PolicyRevision:
		return PolicyChanged
	case r.Current.IntegrationRevision != r.Bound.IntegrationRevision:
		return IntegrationChanged
	case r.ReviewerID != nil && !r.VoteStands:
		return ReviewerChanged
	}
	return ""
}

// End is how a lapsed review is recorded.
type End struct {
	Approval model.ApprovalState
	Call     model.CallState
	Reason   model.Reason
	Kind     string
}

// End returns the final states for a cause.
func (c Cause) End() End {
	if c == Overdue {
		return End{model.ApprovalExpired, model.StateExpired, model.ReasonApprovalExpired, model.KindApprovalExpired}
	}
	return End{model.ApprovalInvalidated, model.StateInvalidated, model.ReasonApprovalInvalidated, model.KindApprovalInvalidated}
}

// Reasons why a person may not vote.
const (
	OwnerCannotReview     model.Reason = "owner_cannot_review"
	PublisherCannotReview model.Reason = "publisher_cannot_review"
	OperatorCannotReview  model.Reason = "operator_cannot_review"
)

// Voter is a person who wants to vote, or whose vote is about to be used.
type Voter struct {
	ID     uuid.UUID
	Active bool
	Roles  []string
}

func (v Voter) has(role string) bool {
	for _, r := range v.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// Ineligible returns why the person may not vote on this review, or an empty
// reason. Whoever owns the agent, wrote the policy or administers Aegis must
// leave the decision to someone else.
func Ineligible(v Voter, r ports.Review) model.Reason {
	switch {
	case !v.Active:
		return model.ReasonForbidden
	case v.has("operator"):
		return OperatorCannotReview
	case !v.has("reviewer"):
		return model.ReasonForbidden
	case v.ID == r.Bound.OwnerID || v.ID == r.Current.OwnerID:
		return OwnerCannotReview
	case r.PublisherID != nil && v.ID == *r.PublisherID:
		return PublisherCannotReview
	}
	return ""
}

var voteReasons = map[model.ApprovalState][]string{
	model.ApprovalApproved: {"verified_with_requester", "matches_ticket"},
	model.ApprovalRejected: {"wrong_target", "not_needed", "insufficient_context", "suspicious_request"},
}

// Vote maps a vote with its reason to the state it leads to.
func Vote(vote, reason string) (model.ApprovalState, bool) {
	state := map[string]model.ApprovalState{"approve": model.ApprovalApproved, "reject": model.ApprovalRejected}[vote]
	for _, known := range voteReasons[state] {
		if known == reason {
			return state, true
		}
	}
	return "", false
}

// Binding is everything that a grant covers. A grant for one binding is
// worthless for any other.
type Binding struct {
	TenantID, CallID, AgentID, OwnerID    uuid.UUID
	CredentialEpoch                       int
	IntegrationID                         uuid.UUID
	IntegrationRevision                   int
	Connector, TargetRef                  string
	ReadCredentialRef, WriteCredentialRef string
	CatalogDigest                         string
	Tool                                  string
	PolicyRevision                        int
	Arguments                             map[string]any
}

// Seal returns the keyed digest of a binding.
func (b Binding) Seal(key []byte) ([]byte, error) {
	canonical, err := strict.Canonical(map[string]any{
		"tenant_id": b.TenantID, "call_id": b.CallID, "agent_id": b.AgentID, "owner_id": b.OwnerID, "credential_epoch": b.CredentialEpoch,
		"integration_id": b.IntegrationID, "integration_revision": b.IntegrationRevision, "catalog_digest": b.CatalogDigest,
		"connector": b.Connector, "target_ref": b.TargetRef,
		"read_credential_ref": b.ReadCredentialRef, "write_credential_ref": b.WriteCredentialRef,
		"tool": b.Tool, "policy_revision": b.PolicyRevision, "arguments": b.Arguments,
	})
	if err != nil {
		return nil, err
	}
	h := hmac.New(sha256.New, key)
	h.Write([]byte("aegis.approval.v2\x00"))
	h.Write(canonical)
	return h.Sum(nil), nil
}

// Matches compares a stored digest with the present binding.
func (b Binding) Matches(key, stored []byte) (bool, error) {
	digest, err := b.Seal(key)
	return err == nil && hmac.Equal(digest, stored), err
}
