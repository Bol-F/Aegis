// Package wire holds the HTTP rules shared by every listener: request IDs,
// host checks, bounded strict bodies and safe responses.
package wire

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/telemetry"
)

// RequestIDHeader is present on every response.
const RequestIDHeader = "Aegis-Request-ID"

type requestIDKey struct{}

// RequestID returns the server-generated ID of the current request.
func RequestID(ctx context.Context) uuid.UUID {
	id, _ := ctx.Value(requestIDKey{}).(uuid.UUID)
	return id
}

// ClientGone reports whether the client ended the request. A query that was cut
// off for that reason says nothing about the database, so it is not a fault.
func ClientGone(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.Canceled)
}

// StorageFailed counts a failed query, unless the client left before it ended.
func StorageFailed(ctx context.Context, metrics *telemetry.Metrics) {
	if !ClientGone(ctx) {
		metrics.Count(telemetry.StorageUnavailable)
	}
}

// Error is the common error body.
type Error struct {
	Reason   model.Reason `json:"reason"`
	CallID   *uuid.UUID   `json:"call_id,omitempty"`
	State    string       `json:"state,omitempty"`
	Decision string       `json:"decision,omitempty"`
}

// JSON writes v with a status. Responses are never cacheable.
func JSON(w http.ResponseWriter, status int, v any) {
	// Without a fixed order the fields of a map move between two answers, and a
	// person who reviews a change would see its facts swap places.
	body, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		status, body = http.StatusInternalServerError, []byte(`{"reason":"internal"}`)
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// Fail writes an error body with a fixed reason.
func Fail(w http.ResponseWriter, status int, reason model.Reason) {
	JSON(w, status, Error{Reason: reason})
}

// Guard assigns the request ID, checks the Host header, recovers from panics
// and sets headers that apply to every response. It ignores any request ID
// sent by the client.
func Guard(next http.Handler, hosts []string, metrics *telemetry.Metrics, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := uuid.New()
		h := w.Header()
		h.Set(RequestIDHeader, id.String())
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// The few public files replace this.
		h.Set("Cache-Control", "no-store")
		if !slices.Contains(hosts, strings.ToLower(r.Host)) {
			metrics.Count(telemetry.InvalidHost)
			Fail(w, http.StatusBadRequest, model.ReasonInvalidHost)
			return
		}
		// After an early refusal the server still waits for the unread body before
		// it answers. That wait gets the same bound as a read.
		defer func() { _ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyDeadline)) }()
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				// The value may hold request data, so log only its type.
				log.Error("handler panic", "request_id", id, "type", panicType(v))
				Fail(w, http.StatusInternalServerError, model.ReasonInternal)
			}
		}()
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

func panicType(v any) string {
	if _, ok := v.(error); ok {
		return "error"
	}
	return "value"
}

// Limit refuses work beyond n concurrent requests instead of queueing it.
func Limit(next http.Handler, n int, metrics *telemetry.Metrics) http.Handler {
	slots := make(chan struct{}, n)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			next.ServeHTTP(w, r)
		default:
			metrics.Count(telemetry.Overloaded)
			Fail(w, http.StatusServiceUnavailable, model.ReasonOverloaded)
		}
	})
}

var (
	// ErrTooLarge means that a body exceeded its limit.
	ErrTooLarge = errors.New("body too large")
	// ErrMediaType means that a body was not plain, uncompressed JSON.
	ErrMediaType = errors.New("unsupported media type")
)

// bodyDeadline bounds how long a client may take to send its body. Without it
// a stalled body would hold a concurrency slot for the whole read timeout.
const bodyDeadline = time.Second

// CheckJSON refuses a body by its headers alone, before anything waits for it.
func CheckJSON(r *http.Request, limit int64) error {
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		return ErrMediaType
	}
	for name, value := range params {
		if name != "charset" || !strings.EqualFold(value, "utf-8") {
			return ErrMediaType
		}
	}
	if enc := r.Header.Values("Content-Encoding"); len(enc) != 0 {
		return ErrMediaType
	}
	if r.ContentLength > limit {
		return ErrTooLarge
	}
	return nil
}

// ReadJSON returns a bounded JSON body. It does not parse it. Listeners that
// know their callers authenticate them between CheckJSON and this read.
func ReadJSON(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	if err := CheckJSON(r, limit); err != nil {
		return nil, err
	}
	// A writer without deadlines, as in some tests, has no connection to stall.
	conn := http.NewResponseController(w)
	_ = conn.SetReadDeadline(time.Now().Add(bodyDeadline))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return nil, ErrTooLarge
		}
		return nil, err
	}
	// The server keeps reading to notice a client that leaves. An old deadline
	// would look like that and cancel the call.
	_ = conn.SetReadDeadline(time.Time{})
	return body, nil
}

// Bearer returns the single bearer token of a request, or an empty string.
func Bearer(r *http.Request) string {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t,") {
		return ""
	}
	return token
}

// Single returns a header that must appear at most once.
func Single(r *http.Request, name string) (value string, ok bool) {
	values := r.Header.Values(name)
	if len(values) > 1 {
		return "", false
	}
	if len(values) == 0 {
		return "", true
	}
	return values[0], true
}
