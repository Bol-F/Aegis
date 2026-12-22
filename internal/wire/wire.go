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

// Error is the common error body.
type Error struct {
	Reason   model.Reason `json:"reason"`
	CallID   *uuid.UUID   `json:"call_id,omitempty"`
	State    string       `json:"state,omitempty"`
	Decision string       `json:"decision,omitempty"`
}

// JSON writes v with a status. Responses are never cacheable.
func JSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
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
		if !slices.Contains(hosts, strings.ToLower(r.Host)) {
			metrics.Count(telemetry.InvalidHost)
			Fail(w, http.StatusBadRequest, model.ReasonInvalidHost)
			return
		}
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

// ReadJSON returns a bounded JSON body. It does not parse it.
func ReadJSON(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		return nil, ErrMediaType
	}
	for name, value := range params {
		if name != "charset" || !strings.EqualFold(value, "utf-8") {
			return nil, ErrMediaType
		}
	}
	if enc := r.Header.Values("Content-Encoding"); len(enc) != 0 {
		return nil, ErrMediaType
	}
	if r.ContentLength > limit {
		return nil, ErrTooLarge
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return nil, ErrTooLarge
		}
		return nil, err
	}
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
