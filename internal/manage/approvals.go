package manage

import (
	"context"
	"maps"
	"net/http"
	"regexp"
	"strconv"
	"uuid"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/review"
	"github.com/Bol-F/Aegis/internal/wire"
)

// Reasons why a vote or a reconciliation came too late.
const (
	alreadyDecided  model.Reason = "already_decided"
	noLongerValid   model.Reason = "invalidated"
	deadlinePassed               = model.ReasonApprovalExpired
	notUnknown      model.Reason = "not_unknown"
	openReviews                  = 100
	decidedReviews               = 50
	effectConfirmed              = string(model.ReasonEffectConfirmed)
	effectNone                   = string(model.ReasonNoEffect)
)

type approvalBody struct {
	ID                  uuid.UUID           `json:"id"`
	CallID              uuid.UUID           `json:"call_id"`
	ETag                string              `json:"etag"`
	State               model.ApprovalState `json:"state"`
	CallState           model.CallState     `json:"call_state"`
	CallReason          model.Reason        `json:"call_reason"`
	CreatedAt           string              `json:"created_at"`
	ExpiresAt           string              `json:"expires_at"`
	Agent               string              `json:"agent"`
	Owner               string              `json:"owner"`
	Tool                string              `json:"tool"`
	Resource            *string             `json:"resource"`
	IntegrationID       string              `json:"integration_id"`
	IntegrationRevision int                 `json:"integration_revision"`
	TargetLabel         string              `json:"target_label"`
	TicketURL           *string             `json:"ticket_url"`
	PolicyRevision      string              `json:"policy_revision"`
	MatchedRule         string              `json:"matched_rule"`
	Facts               map[string]any      `json:"facts"`
	Reviewer            *string             `json:"reviewer"`
	VoteReason          *string             `json:"vote_reason"`
	VotedAt             *string             `json:"voted_at"`
	CanVote             bool                `json:"can_vote"`
	CannotVoteReason    *model.Reason       `json:"cannot_vote_reason"`
}

func isOpen(state model.ApprovalState) bool {
	return state == model.ApprovalPending || state == model.ApprovalApproved
}

// closedFor returns why a review takes no vote any more, or an empty reason.
func closedFor(r ports.Review) model.Reason {
	switch r.State {
	case model.ApprovalExpired:
		return deadlinePassed
	case model.ApprovalInvalidated:
		return noLongerValid
	case model.ApprovalPending:
		switch review.Lapse(r) {
		case "":
			return ""
		case review.Overdue:
			return deadlinePassed
		}
		return noLongerValid
	}
	return alreadyDecided
}

func voter(p identity.Principal) review.Voter {
	return review.Voter{ID: p.Person.ID, Active: p.Person.Active, Roles: p.Person.Roles}
}

func (s *Server) describeReview(r ports.ReviewRecord, p identity.Principal) approvalBody {
	out := approvalBody{ID: r.ID, CallID: r.CallID, ETag: strconv.Itoa(r.Version), State: r.State, CallState: r.CallState, CallReason: r.CallReason,
		CreatedAt: stamp(r.CreatedAt), ExpiresAt: stamp(r.ExpiresAt), Agent: r.Agent, Owner: r.Owner, Tool: r.Tool,
		IntegrationID: r.Integration.Slug, IntegrationRevision: r.Integration.Revision, TargetLabel: r.TargetLabel, TicketURL: s.ticket(r.Integration, r.Resource),
		PolicyRevision: model.RevisionLabel(r.Bound.PolicyRevision), Facts: r.Facts, Reviewer: r.Reviewer, VoteReason: r.VoteReason, VotedAt: stampPtr(r.VotedAt)}
	if tool, known := s.catalog.Tool(r.Tool); known {
		if id := tool.Resource(r.Facts); id != "" {
			out.Resource = &id
		}
	}
	if len(r.MatchedRules) > 0 {
		out.MatchedRule = r.MatchedRules[0]
	}
	// Show what counts now. The sweep stores it within a few seconds.
	if cause := review.Lapse(r.Review); cause != "" && isOpen(r.State) {
		end := cause.End()
		out.State, out.CallState, out.CallReason = end.Approval, end.Call, end.Reason
	}
	reason := closedFor(r.Review)
	if reason == "" {
		reason = review.Ineligible(voter(p), r.Review)
	}
	if out.CanVote = reason == ""; !out.CanVote {
		out.CannotVoteReason = &reason
	}
	return out
}

func (s *Server) approvals(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	q := r.URL.Query()
	state := q.Get("state")
	if len(q) > 1 || (len(q) == 1 && len(q["state"]) != 1) || (state != "" && state != "open" && state != "decided") || (state == "" && q.Has("state")) {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	items := []approvalBody{}
	for _, open := range []bool{true, false} {
		if (state == "open" && !open) || (state == "decided" && open) {
			continue
		}
		found, err := s.store.Reviews(r.Context(), open, map[bool]int{true: openReviews, false: decidedReviews}[open])
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, record := range found {
			items = append(items, s.describeReview(record, p))
		}
	}
	wire.JSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) approval(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	id, ok := pathID(w, r, "approval_id")
	if !ok {
		return
	}
	s.answerReview(w, r, p, id)
}

func (s *Server) answerReview(w http.ResponseWriter, r *http.Request, p identity.Principal, id uuid.UUID) {
	record, err := s.store.Review(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	wire.JSON(w, http.StatusOK, s.describeReview(record, p))
}

// vote records one person's decision. It sends nothing to the target.
func (s *Server) vote(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	id, ok := pathID(w, r, "approval_id")
	if !ok {
		return
	}
	// The session decides which roles count, for example without a second
	// factor. The stored roles are checked again under the lock.
	if !p.Has(Reviewer) && !p.Has(Operator) {
		wire.Fail(w, http.StatusForbidden, model.ReasonForbidden)
		return
	}
	tag, ok := precondition(w, r)
	if !ok {
		return
	}
	var in struct {
		Vote   string `json:"vote"`
		Reason string `json:"reason"`
	}
	if !readInto(w, r, &in) {
		return
	}
	to, ok := review.Vote(in.Vote, in.Reason)
	if !ok {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	err := s.store.InReviewTx(r.Context(), func(ctx context.Context, tx ports.ReviewTx) error {
		cfg, err := tx.LockConfig(ctx)
		if err != nil {
			return err
		}
		s.cfg.Gate.Observe(cfg.Assurance)
		call, rv, err := tx.LockReview(ctx, id)
		if err != nil {
			return err
		}
		active, roles, err := tx.Standing(ctx, p.Person.ID, p.SessionID)
		if err != nil {
			return err
		}
		if reason := review.Ineligible(review.Voter{ID: p.Person.ID, Active: active, Roles: roles}, rv); reason != "" {
			return &refused{http.StatusForbidden, reason}
		}
		if reason := closedFor(rv); reason != "" {
			return &refused{map[bool]int{true: http.StatusGone, false: http.StatusConflict}[reason == deadlinePassed], reason}
		}
		if strconv.Itoa(rv.Version) != tag {
			return errStale
		}
		// An approved call keeps the reason that it still waits for the agent.
		kind := model.KindApprovalGranted
		call.State = model.StateApproved
		if to == model.ApprovalRejected {
			kind, call.State, call.Reason = model.KindApprovalRejected, model.StateRejected, model.ReasonApprovalRejected
		}
		voted, err := tx.Vote(ctx, rv, p.Person.ID, to, in.Reason, call.State, call.Reason)
		if err != nil {
			return err
		}
		if !voted {
			return &refused{http.StatusConflict, alreadyDecided}
		}
		e := call.Event(kind)
		e.SafeSummary = maps.Clone(call.Summary)
		e.SafeSummary[model.SummaryVoteReason] = in.Reason
		return s.record(ctx, tx, p, e)
	})
	if err != nil {
		s.answerError(w, r, err)
		return
	}
	s.answerReview(w, r, p, id)
}

var receiptPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$`)

// reconcile records what an operator found at the target. It never resends the
// request, and the unknown outcome stays in the ledger.
func (s *Server) reconcile(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	id, ok := pathID(w, r, "call_id")
	if !ok {
		return
	}
	var in struct {
		Effect     string `json:"effect"`
		ReceiptRef string `json:"receipt_ref"`
	}
	if !readInto(w, r, &in) {
		return
	}
	if (in.Effect != effectConfirmed && in.Effect != effectNone) || !receiptPattern.MatchString(in.ReceiptRef) {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	err := s.store.InReviewTx(r.Context(), func(ctx context.Context, tx ports.ReviewTx) error {
		cfg, err := tx.LockConfig(ctx)
		if err != nil {
			return err
		}
		s.cfg.Gate.Observe(cfg.Assurance)
		if err := recheck(ctx, tx, p, Operator); err != nil {
			return err
		}
		call, err := tx.LockCall(ctx, id)
		if err != nil {
			return err
		}
		late := &refused{http.StatusConflict, notUnknown}
		if call.State != model.StateUnknown {
			return late
		}
		call.State, call.Reason = model.StateReconciled, model.Reason(in.Effect)
		if moved, err := tx.Reconcile(ctx, id, call.Reason); err != nil || !moved {
			if err == nil {
				err = late
			}
			return err
		}
		e := call.Event(model.KindCallReconciled)
		e.ReceiptRef = &in.ReceiptRef
		return s.record(ctx, tx, p, e)
	})
	if err != nil {
		s.answerError(w, r, err)
		return
	}
	detail, err := s.callDetail(r, p, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	wire.JSON(w, http.StatusOK, detail)
}
