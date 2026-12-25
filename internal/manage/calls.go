package manage

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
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

func (s *Server) parseCallFilter(query string, person uuid.UUID) (ports.CallFilter, bool) {
	// URL.Query drops what it cannot read, and the answer would not say so.
	q, err := url.ParseQuery(query)
	f := ports.CallFilter{State: model.CallState(q.Get("state")), Limit: 50}
	if err != nil {
		return f, false
	}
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
		after, valid := s.cursors.open(q.Get("cursor"), f, person)
		ok = ok && valid
		f.After = &after
	}
	return f, ok
}

// callCursors seals positions in a list of calls. A page of an owner can end at
// a call of somebody else, so a cursor must not say which, and nobody may choose
// a position. A cursor is no permission: every page checks the owner again.
type callCursors struct{ seal cipher.AEAD }

func newCallCursors() (callCursors, error) {
	// A restart ends open lists, so the key never leaves this process.
	var key [32]byte
	_, _ = rand.Read(key[:]) // crypto/rand.Read never returns an error.
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return callCursors{}, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	return callCursors{seal}, err
}

// list names the one list and the one person that a cursor belongs to.
func (callCursors) list(f ports.CallFilter, person uuid.UUID) []byte {
	return fmt.Appendf(nil, "aegis.calls-cursor.v1 %s %s %t", person, f.State, f.Oldest)
}

func (c callCursors) format(at ports.CallCursor, f ports.CallFilter, person uuid.UUID) string {
	// The database has microseconds.
	position := binary.BigEndian.AppendUint64(nil, uint64(at.CreatedAt.UnixMicro()))
	return base64.RawURLEncoding.EncodeToString(c.seal.Seal(nil, nil, append(position, at.ID[:]...), c.list(f, person)))
}

func (c callCursors) open(v string, f ports.CallFilter, person uuid.UUID) (ports.CallCursor, bool) {
	secret, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return ports.CallCursor{}, false
	}
	position, err := c.seal.Open(nil, nil, secret, c.list(f, person))
	if err != nil || len(position) != 8+len(uuid.UUID{}) {
		return ports.CallCursor{}, false
	}
	return ports.CallCursor{CreatedAt: time.UnixMicro(int64(binary.BigEndian.Uint64(position))).UTC(), ID: uuid.UUID(position[8:])}, true
}

// calls lists the calls that are in one state now.
func (s *Server) calls(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	f, ok := s.parseCallFilter(r.URL.RawQuery, p.Person.ID)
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
		out.NextCursor = model.Ptr(s.cursors.format(*end, f, p.Person.ID))
	}
	for _, c := range found {
		state, reason := c.Current()
		out.Items = append(out.Items, callSummary{CallID: c.ID, CreatedAt: stamp(c.CreatedAt), DispatchedAt: stampPtr(c.DispatchedAt), CompletedAt: stampPtr(c.CompletedAt),
			State: state, Reason: reason, Decision: c.Decision, Agent: c.Agent, Owner: c.Owner, Tool: c.Tool, Effect: c.Effect, Resource: c.Resource,
			IntegrationID: c.Integration, ApprovalID: c.ApprovalID})
	}
	wire.JSON(w, http.StatusOK, out)
}
