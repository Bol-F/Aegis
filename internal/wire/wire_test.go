package wire

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/internal/telemetry"
)

// Only a query that nobody cut off tells something about the database.
func TestStorageFailed(t *testing.T) {
	left, cancel := context.WithCancel(t.Context())
	cancel()
	late, stop := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer stop()
	for name, c := range map[string]struct {
		ctx  context.Context
		want int64
	}{"client left": {left, 0}, "deadline passed": {late, 1}, "still waiting": {t.Context(), 1}} {
		m := telemetry.New()
		StorageFailed(c.ctx, m)
		if got := m.Snapshot().Counters[telemetry.StorageUnavailable]; got != c.want {
			t.Errorf("%s: counted %d, want %d", name, got, c.want)
		}
	}
}

// Requests beyond the limit are refused at once and never queued.
func TestLimit(t *testing.T) {
	const n = 128
	entered, release := make(chan struct{}), make(chan struct{})
	h := Guard(Limit(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		entered <- struct{}{}
		<-release
	}), n, &telemetry.Metrics{}), []string{"example.com"}, &telemetry.Metrics{}, slog.New(slog.DiscardHandler))
	send := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		return rec
	}
	done := make(chan struct{})
	for range n {
		go func() { send(); done <- struct{}{} }()
	}
	for range n {
		<-entered
	}
	if rec := send(); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"overloaded"`) || rec.Header().Get(RequestIDHeader) == "" {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
	close(release)
	for range n {
		<-done
	}
	go func() { <-entered }()
	if rec := send(); rec.Code != http.StatusOK {
		t.Errorf("after the release: %d", rec.Code)
	}
}
