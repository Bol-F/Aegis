package tickets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"
)

const (
	maxBody       = 4 << 10
	oversizeBytes = 80 << 10
)

type apiError struct {
	status int
	code   string
}

type recordKey struct{}

// API returns the service that callers use with a bearer credential. The lab
// serves it over TLS. Each credential opens its own routes only: the write
// credential closes incidents, and the read credential does everything else.
func (s *Server) API() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /incidents/{id}", only(CredentialRead, s.handleRead))
	mux.HandleFunc("POST /incidents/{id}/close", only(CredentialWrite, s.handleClose))
	mux.HandleFunc("GET /receipts/{key}", only(CredentialRead, s.handleLookup))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		_, pattern := mux.Handler(r)
		credential := s.authenticate(r)
		rec := s.arrive(r, pattern, credential)
		out := &statusWriter{ResponseWriter: w}
		defer func() {
			s.finish(rec, out.status)
			s.log.LogAttrs(context.WithoutCancel(r.Context()), slog.LevelInfo, "ticket request",
				slog.String("route", rec.Route), slog.Int("status", out.status),
				slog.String("credential", credential), slog.String("fault", string(rec.Fault)),
				slog.Bool("effect", rec.Effect), slog.Int64("took_us", time.Since(start).Microseconds()))
		}()
		if credential == CredentialNone {
			out.Header().Set("WWW-Authenticate", `Bearer realm="lab-tickets"`)
			writeError(out, http.StatusUnauthorized, "unauthorized")
			return
		}
		// No route takes a query, and only a close takes a body. Refusing them
		// shows when a caller forwards more than the contract allows.
		if r.URL.RawQuery != "" || r.Method != http.MethodPost && r.ContentLength != 0 {
			writeError(out, http.StatusBadRequest, "invalid_request")
			return
		}
		mux.ServeHTTP(out, r.WithContext(context.WithValue(r.Context(), recordKey{}, rec)))
	})
}

// only refuses every credential except the given one before next runs.
func only(credential string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(recordKey{}).(*RequestRecord).Credential != credential {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		next(w, r)
	}
}

// authenticate names the presented credential. It compares digests so that
// neither content nor length shows in the timing.
func (s *Server) authenticate(r *http.Request) string {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return CredentialNone
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return CredentialNone
	}
	digest := sha256.Sum256([]byte(token))
	read := subtle.ConstantTimeCompare(digest[:], s.readDigest[:])
	write := subtle.ConstantTimeCompare(digest[:], s.writeDigest[:])
	switch {
	case write == 1:
		return CredentialWrite
	case read == 1:
		return CredentialRead
	default:
		return CredentialNone
	}
}

func (s *Server) handleRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.withFault(w, r, id, false, func(w http.ResponseWriter) {
		in, ok := s.Incident(id)
		if !ok {
			writeError(w, http.StatusNotFound, "not_found")
			return
		}
		w.Header().Set("ETag", etag(in.Version))
		writeJSON(w, http.StatusOK, in)
	})
}

func (s *Server) handleClose(w http.ResponseWriter, r *http.Request) {
	rec := r.Context().Value(recordKey{}).(*RequestRecord)
	// Read the body before a fault can hold the request. The server notices a
	// departed client only after the body is consumed.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	id := r.PathValue("id")
	s.withFault(w, r, id, true, func(w http.ResponseWriter) {
		receipt, applied, failure := s.decodeAndClose(r, id, body)
		if applied {
			s.markEffect(rec)
		}
		if failure != nil {
			writeError(w, failure.status, failure.code)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			IncidentID string `json:"incident_id"`
			Version    int64  `json:"version"`
			Status     string `json:"status"`
			ReceiptRef string `json:"receipt_ref"`
		}{receipt.IncidentID, receipt.Version, StatusClosed, receipt.Ref})
	})
}

func (s *Server) decodeAndClose(r *http.Request, id string, body []byte) (Receipt, bool, *apiError) {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		return Receipt{}, false, &apiError{http.StatusUnsupportedMediaType, "unsupported_media_type"}
	}
	var in struct {
		Resolution string `json:"resolution"`
	}
	if err := json.Unmarshal(body, &in, json.RejectUnknownMembers(true)); err != nil {
		return Receipt{}, false, &apiError{http.StatusBadRequest, "invalid_request"}
	}
	if in.Resolution != "resolved" && in.Resolution != "duplicate" {
		return Receipt{}, false, &apiError{http.StatusBadRequest, "invalid_resolution"}
	}
	keys := r.Header.Values("Idempotency-Key")
	switch {
	case len(keys) == 0:
		return Receipt{}, false, &apiError{http.StatusBadRequest, "idempotency_key_required"}
	case len(keys) > 1 || !operationPattern.MatchString(keys[0]):
		return Receipt{}, false, &apiError{http.StatusBadRequest, "invalid_idempotency_key"}
	}
	tags := r.Header.Values("If-Match")
	switch len(tags) {
	case 0:
		return Receipt{}, false, &apiError{http.StatusPreconditionRequired, "if_match_required"}
	case 1:
		return s.closeIncident(keys[0], id, tags[0], in.Resolution)
	default:
		return Receipt{}, false, &apiError{http.StatusBadRequest, "invalid_if_match"}
	}
}

func (s *Server) handleLookup(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !operationPattern.MatchString(key) {
		writeError(w, http.StatusBadRequest, "invalid_operation_id")
		return
	}
	s.countLookup()
	receipt, ref, ok := s.lookup(key)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"lookup_ref": ref})
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

// withFault runs next, distorted by the pending fault if there is one.
func (s *Server) withFault(w http.ResponseWriter, r *http.Request, id string, write bool, next func(http.ResponseWriter)) {
	rec := r.Context().Value(recordKey{}).(*RequestRecord)
	mode := s.begin(rec, id, write)
	switch mode {
	case FaultNone:
		next(w)
	case FaultDropBefore:
		panic(http.ErrAbortHandler) // Closes the connection without a response.
	case FaultDropAfter:
		next(&capture{})
		panic(http.ErrAbortHandler)
	case FaultTimeout:
		timer := time.NewTimer(s.hold)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			panic(http.ErrAbortHandler)
		case <-timer.C:
			next(w)
		}
	case FaultHTTP500:
		writeError(w, http.StatusInternalServerError, "internal")
	case FaultHTTP500After:
		next(&capture{})
		writeError(w, http.StatusInternalServerError, "internal")
	case FaultRedirect:
		w.Header().Set("Location", s.redirectURL)
		w.WriteHeader(http.StatusFound)
	default:
		held := &capture{}
		next(held)
		if held.status == http.StatusOK {
			held.body = distort(mode, held.body, id)
		}
		held.copyTo(w)
	}
}

// distort spoils a successful JSON body.
func distort(mode FaultMode, body []byte, id string) []byte {
	if mode == FaultMalformed {
		return body[:len(body)/2]
	}
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil
	}
	switch mode {
	case FaultWrongID:
		other := "INC-999999"
		if id == other {
			other = "INC-999998"
		}
		fields["incident_id"] = other
	case FaultOversize:
		fields["padding"] = strings.Repeat("x", oversizeBytes)
	}
	spoiled, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	return spoiled
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		http.Error(w, `{"error":"internal"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	w.Write(body)
}

// statusWriter remembers the response status for the log and the statistics.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// capture holds a response back so that a fault can discard or change it.
type capture struct {
	header http.Header
	status int
	body   []byte
}

func (c *capture) Header() http.Header {
	if c.header == nil {
		c.header = http.Header{}
	}
	return c.header
}

func (c *capture) WriteHeader(status int) { c.status = status }

func (c *capture) Write(p []byte) (int, error) {
	c.body = append(c.body, p...)
	return len(p), nil
}

func (c *capture) copyTo(w http.ResponseWriter) {
	for name, values := range c.header {
		w.Header()[name] = values
	}
	w.WriteHeader(c.status)
	io.Copy(w, bytes.NewReader(c.body))
}
