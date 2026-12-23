package manage

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/wire"
)

type callSummary struct {
	CallID        uuid.UUID  `json:"call_id"`
	CreatedAt     string     `json:"created_at"`
	DispatchedAt  *string    `json:"dispatched_at"`
	CompletedAt   *string    `json:"completed_at"`
	State         string     `json:"state"`
	Reason        string     `json:"reason"`
	Decision      string     `json:"decision"`
	Agent         string     `json:"agent"`
	Owner         string     `json:"owner"`
	Tool          string     `json:"tool"`
	Effect        string     `json:"effect"`
	Resource      string     `json:"resource"`
	IntegrationID string     `json:"integration_id"`
	ApprovalID    *uuid.UUID `json:"approval_id"`
}

var callParameters = []string{"state", "order", "limit", "cursor"}

func parseCallFilter(q url.Values) (ports.CallFilter, bool) {
	f := ports.CallFilter{State: model.CallState(q.Get("state")), Limit: 50}
	for name, values := range q {
		if len(values) != 1 || !slices.Contains(callParameters, name) {
			return f, false
		}
	}
	ok := f.State.Valid()
	if q.Has("order") {
		f.Oldest = q.Get("order") == "oldest"
		ok = ok && (f.Oldest || q.Get("order") == "newest")
	}
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		ok = ok && err == nil && n >= 1 && n <= 100
		f.Limit = n
	}
	if q.Has("cursor") {
		after, valid := parseCursor(q.Get("cursor"))
		ok = ok && valid
		f.After = &after
	}
	return f, ok
}

// A cursor is a position and no permission. The database has microseconds.
func formatCursor(c ports.CallCursor) string {
	return strconv.FormatInt(c.CreatedAt.UnixMicro(), 10) + "_" + c.ID.String()
}

func parseCursor(v string) (ports.CallCursor, bool) {
	at, id, _ := strings.Cut(v, "_")
	micro, err := strconv.ParseInt(at, 10, 64)
	// The database holds no time outside this range.
	if err != nil || micro < 0 || micro > time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC).UnixMicro() {
		return ports.CallCursor{}, false
	}
	parsed, err := uuid.Parse(id)
	return ports.CallCursor{CreatedAt: time.UnixMicro(micro).UTC(), ID: parsed}, err == nil
}

// calls lists the calls that are in one state now.
func (s *Server) calls(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	f, ok := parseCallFilter(r.URL.Query())
	if !ok {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	if !p.Has(Analyst, Operator) {
		f.OwnedBy = &p.Person.ID
	}
	limit := f.Limit
	f.Limit++ // One more tells whether there is another page.
	page, err := s.evidence.Calls(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	found, end := page.Items, page.End
	if len(found) > limit {
		found = found[:limit]
		end = &ports.CallCursor{CreatedAt: found[limit-1].CreatedAt, ID: found[limit-1].ID}
	}
	out := struct {
		Items      []callSummary `json:"items"`
		NextCursor *string       `json:"next_cursor"`
		HasMore    bool          `json:"has_more"`
	}{Items: []callSummary{}, HasMore: end != nil}
	if end != nil {
		out.NextCursor = model.Ptr(formatCursor(*end))
	}
	for _, c := range found {
		state, reason := c.Current()
		out.Items = append(out.Items, callSummary{CallID: c.ID, CreatedAt: stamp(c.CreatedAt), DispatchedAt: stampPtr(c.DispatchedAt), CompletedAt: stampPtr(c.CompletedAt),
			State: state, Reason: reason, Decision: c.Decision, Agent: c.Agent, Owner: c.Owner, Tool: c.Tool, Effect: c.Effect, Resource: c.Resource,
			IntegrationID: c.Integration, ApprovalID: c.ApprovalID})
	}
	wire.JSON(w, http.StatusOK, out)
}
