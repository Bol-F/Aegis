package manage

import (
	json "encoding/json/v2"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/wire"
)

// recorded is the part of a signed payload that the UI may show.
type recorded struct {
	Seq            string         `json:"seq"`
	EventID        string         `json:"event_id"`
	At             string         `json:"at"`
	Kind           string         `json:"kind"`
	ActorType      string         `json:"actor_type"`
	Tool           *string        `json:"tool"`
	CallID         *string        `json:"call_id"`
	Decision       *string        `json:"decision"`
	State          *string        `json:"state"`
	Reason         *string        `json:"reason"`
	PolicyRevision *int           `json:"policy_revision"`
	RequestID      *string        `json:"request_id"`
	CredentialID   *string        `json:"credential_id"`
	SafeSummary    map[string]any `json:"safe_summary"`
	ReceiptRef     *string        `json:"target_receipt_ref"`

	AgentID             *string  `json:"agent_id"`
	IntegrationID       *string  `json:"integration_id"`
	IntegrationRevision *int     `json:"integration_revision"`
	MatchedRules        []string `json:"matched_rules"`
	ApprovalID          *string  `json:"approval_id"`
}

type eventRow struct {
	Seq            string  `json:"seq"`
	EventID        string  `json:"event_id"`
	At             string  `json:"at"`
	Kind           string  `json:"kind"`
	Actor          *string `json:"actor"`
	ActorType      string  `json:"actor_type"`
	Agent          *string `json:"agent"`
	Tool           *string `json:"tool"`
	CallID         *string `json:"call_id"`
	Decision       *string `json:"decision"`
	State          *string `json:"state"`
	Reason         *string `json:"reason"`
	PolicyRevision *string `json:"policy_revision"`
	Resource       *string `json:"resource"`
}

type timelineEvent struct {
	eventRow
	RequestID    *string        `json:"request_id"`
	CredentialID *string        `json:"credential_id"`
	SafeSummary  map[string]any `json:"safe_summary"`
	Verified     bool           `json:"verified"`
}

func (s *Server) project(e ports.StoredEvent) (eventRow, recorded, error) {
	var p recorded
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return eventRow{}, p, err
	}
	row := eventRow{Seq: p.Seq, EventID: p.EventID, At: p.At, Kind: p.Kind, Actor: e.ActorLabel, ActorType: p.ActorType,
		Agent: e.AgentLabel, Tool: p.Tool, CallID: p.CallID, Decision: p.Decision, State: p.State, Reason: p.Reason}
	if p.PolicyRevision != nil {
		row.PolicyRevision = model.Ptr(model.RevisionLabel(*p.PolicyRevision))
	}
	if tool, known := s.catalog.Tool(text(p.Tool)); known && p.CallID != nil {
		if id := tool.Resource(p.SafeSummary); id != "" {
			row.Resource = &id
		}
	}
	// A refused request led to no decision, so its record has a fixed code
	// where others have a reason.
	if code, ok := p.SafeSummary["validation_code"].(string); ok && p.Kind == model.KindRequestRejected && row.Reason == nil {
		row.Reason = &code
	}
	return row, p, nil
}

var (
	labelPattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,62}$`)
	knownFilters = []string{"after_seq", "before_seq", "limit", "from", "to", "agent", "tool", "call_id", "decision"}
)

func parseFilter(q url.Values) (ports.EventFilter, bool) {
	f := ports.EventFilter{Limit: 50}
	for name, values := range q {
		if len(values) != 1 || !slices.Contains(knownFilters, name) {
			return f, false
		}
	}
	ok := true
	seq := func(name string) *int64 {
		if !q.Has(name) {
			return nil
		}
		n, err := strconv.ParseInt(q.Get(name), 10, 64)
		ok = ok && err == nil && n >= 0
		return &n
	}
	when := func(name string) *time.Time {
		if !q.Has(name) {
			return nil
		}
		t, err := time.Parse(time.RFC3339Nano, q.Get(name))
		ok = ok && err == nil
		return &t
	}
	label := func(name string) string {
		v := q.Get(name)
		ok = ok && (!q.Has(name) || labelPattern.MatchString(v))
		return v
	}
	f.After, f.Before = seq("after_seq"), seq("before_seq")
	f.From, f.To = when("from"), when("to")
	f.Agent, f.Tool = label("agent"), label("tool")
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		ok = ok && err == nil && n >= 1 && n <= 100
		f.Limit = n
	}
	if q.Has("call_id") {
		id, err := uuid.Parse(q.Get("call_id"))
		ok = ok && err == nil
		f.CallID = &id
	}
	if f.Decision = q.Get("decision"); f.Decision != "" || q.Has("decision") {
		ok = ok && model.Decision(f.Decision).Valid()
	}
	return f, ok && (f.After == nil || f.Before == nil)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	f, ok := parseFilter(r.URL.Query())
	if !ok {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	if !p.Has(Analyst, Operator) {
		f.OwnedBy = &p.Person.ID
	}
	page, err := s.evidence.Events(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := struct {
		Items         []eventRow `json:"items"`
		NextAfterSeq  string     `json:"next_after_seq"`
		NextBeforeSeq *string    `json:"next_before_seq"`
		HasMore       bool       `json:"has_more"`
	}{Items: []eventRow{}, NextAfterSeq: strconv.FormatInt(page.Examined, 10), HasMore: page.HasMore}
	for _, e := range page.Items {
		row, _, err := s.project(e)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out.Items = append(out.Items, row)
	}
	if page.NextBefore != nil {
		out.NextBeforeSeq = model.Ptr(strconv.FormatInt(*page.NextBefore, 10))
	}
	wire.JSON(w, http.StatusOK, out)
}

type callDetail struct {
	CallID              uuid.UUID        `json:"call_id"`
	RequestID           uuid.UUID        `json:"request_id"`
	CredentialID        uuid.UUID        `json:"credential_id"`
	CreatedAt           string           `json:"created_at"`
	CompletedAt         *string          `json:"completed_at"`
	State               string           `json:"state"`
	Decision            string           `json:"decision"`
	Reason              string           `json:"reason"`
	Agent               string           `json:"agent"`
	AgentID             uuid.UUID        `json:"agent_id"`
	Owner               string           `json:"owner"`
	Tool                string           `json:"tool"`
	Effect              string           `json:"effect"`
	Resource            string           `json:"resource"`
	IntegrationID       string           `json:"integration_id"`
	IntegrationRevision int              `json:"integration_revision"`
	PolicyRevision      string           `json:"policy_revision"`
	MatchedRules        []string         `json:"matched_rules"`
	SafeSummary         map[string]any   `json:"safe_summary"`
	DispatchReserved    bool             `json:"dispatch_reserved"`
	TargetReceiptRef    *string          `json:"target_receipt_ref"`
	ApprovalID          *uuid.UUID       `json:"approval_id"`
	Reconciliation      *reconciliation  `json:"reconciliation"`
	CanReconcile        bool             `json:"can_reconcile"`
	Verification        verificationBody `json:"verification"`
	Events              []timelineEvent  `json:"events"`
}

type reconciliation struct {
	Effect     string `json:"effect"`
	ReceiptRef string `json:"receipt_ref"`
	By         string `json:"by"`
	At         string `json:"at"`
}

type verificationBody struct {
	Status      string  `json:"status"`
	VerifiedSeq *string `json:"verified_seq"`
	ReportedAt  *string `json:"reported_at"`
}

// covered reports whether the verifier has confirmed an event. After a
// mismatch nothing counts as confirmed.
func covered(a ports.LedgerAssurance, seq int64) bool {
	return !a.Mismatch && a.CheckpointAt != nil && seq <= a.CheckpointSeq
}

// verification describes independent verification up to one event.
func verification(a ports.LedgerAssurance, last int64) verificationBody {
	out := verificationBody{Status: "none", ReportedAt: stampPtr(a.ReportedAt)}
	if a.CheckpointAt != nil {
		out.VerifiedSeq = model.Ptr(strconv.FormatInt(a.CheckpointSeq, 10))
	}
	switch {
	case a.ReportedAt == nil:
	case a.Mismatch:
		out.Status = "mismatch"
	case a.Stale:
		out.Status = "stale"
	case last <= a.CheckpointSeq:
		out.Status = "verified"
	default:
		out.Status = "partial"
	}
	return out
}

func text(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func stamp(t time.Time) string { return t.UTC().Format(model.TimeFormat) }

func stampPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return model.Ptr(stamp(*t))
}

func (s *Server) call(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	id, err := uuid.Parse(r.PathValue("call_id"))
	if err != nil {
		wire.Fail(w, http.StatusNotFound, model.ReasonNotFound)
		return
	}
	detail, err := s.callDetail(r, p, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	wire.JSON(w, http.StatusOK, detail)
}

// matches reports whether the record of a call says what its signed events
// say. The record itself carries no signature. Its two times are the only
// facts that no event repeats.
//
// Without its descriptor nobody can say which fact of a tool is the resource,
// or whether the tool reads or writes. The resource must then at least be one of
// the signed facts.
//
// removed means that the owner may have removed the first events, or all of
// them. The rest must still fit.
func (s *Server) matches(c ports.CallRecord, events []ports.StoredEvent, removed bool) bool {
	var first, last *recorded
	var lastRow eventRow
	var receipt string
	permitted := false
	for _, e := range events {
		row, rec, err := s.project(e)
		if err != nil {
			return false
		}
		if first == nil {
			first = &rec
		}
		if rec.State != nil {
			last, lastRow = &rec, row
		}
		permitted = permitted || rec.Kind == model.KindCallPermitted
		// A reconciliation names its receipt in the event only.
		if rec.Kind == model.KindCallSucceeded {
			receipt = text(rec.ReceiptRef)
		}
	}
	if last == nil {
		return removed
	}
	for name, value := range c.SafeSummary {
		// A vote and a lapse add their cause to the event.
		if !reflect.DeepEqual(last.SafeSummary[name], value) {
			return false
		}
	}
	if tool, known := s.catalog.Tool(c.Tool); known {
		if string(tool.Effect) != c.Effect || text(lastRow.Resource) != c.Resource {
			return false
		}
	} else if !slices.Contains(slices.Collect(maps.Values(last.SafeSummary)), any(c.Resource)) {
		return false
	}
	return text(last.State) == c.State && text(last.Decision) == c.Decision && text(last.Reason) == c.Reason &&
		(removed || text(first.RequestID) == c.RequestID.String() && text(first.CredentialID) == c.CredentialID.String()) &&
		text(last.AgentID) == c.AgentID.String() && text(last.Tool) == c.Tool &&
		text(last.IntegrationID) == c.IntegrationID.String() && number(last.IntegrationRevision) == c.IntegrationRevision &&
		number(last.PolicyRevision) == c.PolicyRevision && slices.Equal(last.MatchedRules, c.MatchedRules) &&
		(c.ApprovalID == nil) == (last.ApprovalID == nil) && (c.ApprovalID == nil || *last.ApprovalID == c.ApprovalID.String()) &&
		(removed || permitted == (c.DispatchedAt != nil)) && receipt == text(c.ReceiptRef)
}

// complete reports whether a call must still have all its events. Its first one
// is there, or it is open and the owner cannot have removed any.
func (s *Server) complete(c ports.CallRecord, events []ports.StoredEvent) bool {
	switch model.CallState(c.State) {
	case model.StatePending, model.StateApproved, model.StateDispatching, model.StateUnknown:
		return true
	}
	if len(events) == 0 {
		return false
	}
	_, first, err := s.project(events[0])
	// After a review the permit is not the first event.
	return err != nil || first.Kind == model.KindCallDenied || first.Kind == model.KindApprovalRequested ||
		first.Kind == model.KindCallPermitted && first.ApprovalID == nil
}

func number(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

func (s *Server) callDetail(r *http.Request, p identity.Principal, id uuid.UUID) (callDetail, error) {
	c, err := s.evidence.Call(r.Context(), id)
	if err != nil {
		return callDetail{}, err
	}
	// A reviewer needs the call behind a review, and no other.
	if !p.Has(Analyst, Operator) && c.OwnerID != p.Person.ID && !(p.Has(Reviewer) && c.ApprovalID != nil) {
		return callDetail{}, ports.ErrNotFound
	}
	page, err := s.evidence.Events(r.Context(), ports.EventFilter{CallID: &id, After: model.Ptr(int64(0)), Limit: 100})
	if err != nil {
		return callDetail{}, err
	}
	assurance, err := s.store.Assurance(r.Context())
	if err != nil {
		return callDetail{}, err
	}
	consistent, removed := s.matches(c, page.Items, false), false
	if !consistent {
		// The call may have moved between the two reads.
		now, err := s.evidence.Call(r.Context(), id)
		if err != nil {
			return callDetail{}, err
		}
		consistent, c = s.matches(now, page.Items, false) || now.State != c.State, now
	}
	if !consistent {
		through, err := s.store.Removed(r.Context())
		if err != nil {
			return callDetail{}, err
		}
		// Its first event is as old as the call. Nothing proves that time, so such
		// a call never counts as verified.
		if through != nil && !c.CreatedAt.After(*through) && !s.complete(c, page.Items) {
			removed = s.matches(c, page.Items, true)
		}
	}
	c.State, c.Reason = c.Current()
	var last int64
	proven := evidence.Authentic
	out := callDetail{CallID: c.ID, RequestID: c.RequestID, CredentialID: c.CredentialID, CreatedAt: stamp(c.CreatedAt),
		CompletedAt: stampPtr(c.CompletedAt), State: c.State, Decision: c.Decision, Reason: c.Reason, Agent: c.Agent, AgentID: c.AgentID,
		Owner: c.Owner, Tool: c.Tool, Effect: c.Effect, Resource: c.Resource, IntegrationID: c.Integration,
		IntegrationRevision: c.IntegrationRevision, PolicyRevision: model.RevisionLabel(c.PolicyRevision), MatchedRules: c.MatchedRules,
		SafeSummary: c.SafeSummary, DispatchReserved: c.DispatchedAt != nil, TargetReceiptRef: c.ReceiptRef,
		ApprovalID: c.ApprovalID, CanReconcile: p.Has(Operator) && c.State == string(model.StateUnknown), Events: []timelineEvent{}}
	for _, e := range page.Items {
		last = max(last, e.Seq)
		row, rec, err := s.project(e)
		if err != nil {
			return callDetail{}, err
		}
		if rec.Kind == model.KindCallReconciled {
			out.Reconciliation = &reconciliation{Effect: text(rec.Reason), ReceiptRef: text(rec.ReceiptRef), By: text(row.Actor), At: rec.At}
		}
		// The verifier confirmed what was stored at that time. The signature
		// shows whether this is still what is stored.
		signature := evidence.Check(ports.LedgerRecord{Payload: e.Payload, Tag: e.Tag}, e.Seq, s.auditKeys)
		proven = min(proven, signature)
		out.Events = append(out.Events, timelineEvent{eventRow: row, RequestID: rec.RequestID, CredentialID: rec.CredentialID, SafeSummary: rec.SafeSummary,
			Verified: signature == evidence.Authentic && covered(assurance, e.Seq)})
	}
	out.Verification = verification(assurance, last)
	_, known := s.catalog.Tool(c.Tool)
	switch {
	case proven == evidence.Forged, !consistent && !removed:
		out.Verification.Status = "mismatch"
	case !known && out.Verification.Status != "mismatch":
		out.Verification.Status = "unavailable"
	case (removed || proven == evidence.Foreign) && out.Verification.Status == "verified":
		out.Verification.Status = "partial"
	}
	return out, nil
}
