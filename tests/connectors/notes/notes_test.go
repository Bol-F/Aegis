package notes_test

import (
	"context"
	"crypto/x509"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	test "github.com/Bol-F/Aegis/tests/connectors"
	"github.com/Bol-F/Aegis/tests/connectors/notes"
	"github.com/Bol-F/Aegis/tests/connectors/notes/service"
)

// lab is the registry of a release with the test connectors, and two targets.
type lab struct {
	t        *testing.T
	catalog  *connectors.Catalog
	targets  map[string]connectors.Target
	registry *connectors.Registry
	notes    *service.Service
	tickets  int
}

func serve(t *testing.T, h http.Handler) connectors.Target {
	s := httptest.NewUnstartedServer(h)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	return connectors.Target{Origin: s.URL, RootCAs: roots, Networks: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")},
		Credentials: map[string]string{"r": "read-secret", "w": "write-secret"}}
}

func newLab(t *testing.T, handler func(*service.Service) http.Handler) *lab {
	t.Helper()
	l := &lab{t: t, notes: service.New("read-secret", "write-secret")}
	var err error
	if l.catalog, err = connectors.NewCatalog(append(connectors.BuiltIn(), test.All()...)); err != nil {
		t.Fatal(err)
	}
	shelf := serve(t, handler(l.notes))
	shelf.Connector, shelf.Settings = notes.Connector.Kind, []byte(`{"shelves":["blue"]}`)
	l.targets = map[string]connectors.Target{"shelf": shelf, "lab": serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { l.tickets++ }))}
	if l.registry, err = connectors.NewRegistry(l.catalog, l.targets, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	return l
}

func (l *lab) integration(kind, target string) ports.Integration {
	return ports.Integration{Connector: kind, TargetRef: target, ReadCredential: "r", WriteCredential: "w", CatalogDigest: l.catalog.Digest(kind)}
}

func (l *lab) call(in ports.Integration, tool, note string) ports.Outcome {
	l.t.Helper()
	described, _ := l.catalog.Tool(tool)
	args, err := described.Decode([]byte(`{"note":"` + note + `"}`))
	if err != nil {
		l.t.Fatal(err)
	}
	c, err := l.registry.For(in)
	if err != nil {
		l.t.Fatal(err)
	}
	return c.Invoke(context.Background(), ports.Invocation{OperationID: uuid.New(), Action: model.Action{Tool: tool, Args: args}})
}

func TestNotes(t *testing.T) {
	l := newLab(t, func(s *service.Service) http.Handler { return s })
	in := l.integration(notes.Connector.Kind, "shelf")
	expect := func(o ports.Outcome, status ports.OutcomeStatus, reason model.Reason, receipt bool) {
		t.Helper()
		if o.Status != status || o.Reason != reason || (o.ReceiptRef != "") != receipt || (o.Result != nil) != (status == ports.OutcomeSucceeded) {
			t.Errorf("%+v, want status %d, %s", o, status, reason)
		}
	}
	expect(l.call(in, notes.ReadTool, "blue/7"), ports.OutcomeSucceeded, model.ReasonCompleted, false)
	expect(l.call(in, notes.WriteTool, "blue/7"), ports.OutcomeSucceeded, model.ReasonCompleted, true)
	expect(l.call(in, notes.WriteTool, "blue/7"), ports.OutcomeFailed, model.ReasonTargetConflict, false)
	expect(l.call(in, notes.WriteTool, "blue/404"), ports.OutcomeFailed, model.ReasonTargetNotFound, false)
	l.notes.Fail(service.After)
	expect(l.call(in, notes.WriteTool, "blue/8"), ports.OutcomeUnknown, model.ReasonOutcomeUnknown, false)
	l.notes.Fail(service.Before)
	expect(l.call(in, notes.WriteTool, "blue/9"), ports.OutcomeUnknown, model.ReasonOutcomeUnknown, false)
	if l.notes.Marked() != 2 {
		t.Errorf("%d notes are marked", l.notes.Marked())
	}
	if want := []string{"GET /shelves/blue/notes/7 read", "PUT /shelves/blue/notes/7/read write", "PUT /shelves/blue/notes/7/read write",
		"PUT /shelves/blue/notes/404/read write", "PUT /shelves/blue/notes/8/read write", "PUT /shelves/blue/notes/9/read write"}; !slices.Equal(l.notes.Requests(), want) {
		t.Errorf("requests %q", l.notes.Requests())
	}
}

// Nothing leaves the process for a shelf that is not listed, or when a changed
// row pairs a connector with the target of another one.
func TestNothingSent(t *testing.T) {
	l := newLab(t, func(s *service.Service) http.Handler { return s })
	for name, x := range map[string]struct {
		in   ports.Integration
		note string
	}{
		"shelf that is not listed":  {l.integration("notes@1", "shelf"), "red/7"},
		"target of tickets@1":       {l.integration("notes@1", "lab"), "blue/7"},
		"tickets@1 with its target": {l.integration("tickets@1", "shelf"), "blue/7"},
		"later major":               {l.integration("notes@2", "shelf"), "blue/7"},
	} {
		for _, tool := range []string{notes.ReadTool, notes.WriteTool} {
			if o := l.call(x.in, tool, x.note); o.Status != ports.OutcomeFailed || o.Reason != model.ReasonDispatchDisabled {
				t.Errorf("%s: %+v", name, o)
			}
		}
	}
	if len(l.notes.Requests()) != 0 || l.tickets != 0 {
		t.Errorf("sent %q and %d requests to the ticket service", l.notes.Requests(), l.tickets)
	}
}

// A result is about the requested note, and an unclear answer to a write is
// never read as "nothing happened".
func TestNotesAnswers(t *testing.T) {
	var status int
	var body string
	l := newLab(t, func(*service.Service) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		})
	})
	in := l.integration(notes.Connector.Kind, "shelf")
	for name, x := range map[string]struct {
		status      int
		body        string
		read, write ports.OutcomeStatus
	}{
		"good":             {200, `{"note":"blue/7","words":3,"receipt":"note-1"}`, ports.OutcomeSucceeded, ports.OutcomeSucceeded},
		"another note":     {200, `{"note":"blue/8","words":3,"receipt":"note-1"}`, ports.OutcomeFailed, ports.OutcomeUnknown},
		"no receipt":       {200, `{"note":"blue/7","words":3}`, ports.OutcomeSucceeded, ports.OutcomeUnknown},
		"no words":         {200, `{"note":"blue/7","receipt":"note-1"}`, ports.OutcomeFailed, ports.OutcomeUnknown},
		"not JSON":         {200, `blue/7`, ports.OutcomeFailed, ports.OutcomeUnknown},
		"conflict":         {409, `{}`, ports.OutcomeFailed, ports.OutcomeFailed},
		"not found":        {404, `{}`, ports.OutcomeFailed, ports.OutcomeFailed},
		"too many":         {429, `{}`, ports.OutcomeFailed, ports.OutcomeUnknown},
		"error of service": {500, `{}`, ports.OutcomeFailed, ports.OutcomeUnknown},
		"redirect":         {307, `{}`, ports.OutcomeFailed, ports.OutcomeUnknown},
	} {
		status, body = x.status, x.body
		if o := l.call(in, notes.ReadTool, "blue/7"); o.Status != x.read {
			t.Errorf("read, %s: %+v", name, o)
		}
		if o := l.call(in, notes.WriteTool, "blue/7"); o.Status != x.write {
			t.Errorf("write, %s: %+v", name, o)
		}
	}
}

// The setting is checked at the start, and no message repeats it.
func TestShelves(t *testing.T) {
	l := newLab(t, func(s *service.Service) http.Handler { return s })
	for _, settings := range []string{``, `null`, `{}`, `{"shelves":[]}`, `{"shelves":["canary-4711"],"more":1}`, `{"shelves":"canary-4711"}`, `{"shelves":["canary 4711"]}`, `{"shelves":["blue",""]}`} {
		target := l.targets["shelf"]
		target.Settings = []byte(settings)
		if settings == "" {
			target.Settings = nil
		}
		_, err := connectors.NewRegistry(l.catalog, map[string]connectors.Target{"shelf": target}, slog.New(slog.DiscardHandler))
		if err == nil || strings.Contains(err.Error(), "4711") {
			t.Errorf("%s: %v", settings, err)
		}
	}
}
