package connectors

import (
	"bytes"
	"crypto/x509"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// careless is a connector with a mistake in one of its functions.
type careless struct {
	request func() (spec.Request, error)
	outcome func() ports.Outcome
}

func (c careless) Request(ports.Invocation) (spec.Request, error)     { return c.request() }
func (c careless) Outcome(ports.Invocation, spec.Reply) ports.Outcome { return c.outcome() }

// A mistake in a connector never leaves a call open, never hides that a write
// may have happened, and hands no undeclared field to an agent.
func TestCarelessConnector(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&out, nil))
	var requests int
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer s.Close()
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	reader, writer := synthetic("x.get", 1), synthetic("x.set", 1)
	writer.Effect, writer.MinimumDecision = model.Write, model.RequireApproval
	schema := []byte(`{"type":"object","additionalProperties":false,"required":["words"],"properties":{"words":{"type":"integer"},"state":{"type":"string"}}}`)
	reader.OutputSchema, writer.OutputSchema = schema, schema

	good := map[model.Effect]spec.Request{model.Read: {Method: "GET", Path: "/a"}, model.Write: {Method: "POST", Path: "/a", Body: []byte("{}")}}
	done := func(result map[string]any) func() ports.Outcome {
		return func() ports.Outcome {
			return ports.Outcome{Status: ports.OutcomeSucceeded, Result: result, ReceiptRef: "r-1"}
		}
	}
	broken := func() ports.Outcome { panic("canary-4711 of a target") }
	for name, x := range map[string]struct {
		build       bool // the request can be built
		outcome     func() ports.Outcome
		read, write ports.Outcome
		sent        int
	}{
		"no request":       {false, done(map[string]any{"words": 1}), spec.Failed(model.ReasonInternal), spec.Failed(model.ReasonInternal), 0},
		"no judgment":      {true, broken, spec.Failed(model.ReasonTargetInvalid), spec.Unknown(), 1},
		"undeclared field": {true, done(map[string]any{"words": 1, "text": "canary-4711"}), spec.Failed(model.ReasonTargetInvalid), spec.Unknown(), 1},
		"missing field":    {true, done(map[string]any{"state": "open"}), spec.Failed(model.ReasonTargetInvalid), spec.Unknown(), 1},
		"declared fields":  {true, done(map[string]any{"words": 1}), ports.Outcome{Status: ports.OutcomeSucceeded, Reason: model.ReasonCompleted}, ports.Outcome{Status: ports.OutcomeSucceeded, Reason: model.ReasonCompleted, ReceiptRef: "r-1"}, 1},
	} {
		for effect, tool := range map[model.Effect]ports.Tool{model.Read: reader, model.Write: writer} {
			c := connector("careless@1", []ports.Tool{reader, writer})
			c.Build = func([]byte) (spec.Exchange, error) {
				return careless{func() (spec.Request, error) {
					if !x.build {
						panic("canary-4711 in the arguments")
					}
					return good[effect], nil
				}, x.outcome}, nil
			}
			catalog, err := NewCatalog([]spec.Connector{c})
			if err != nil {
				t.Fatal(err)
			}
			r, err := NewRegistry(catalog, map[string]Target{"lab": {Connector: "careless@1", Origin: s.URL, RootCAs: roots, Networks: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Credentials: map[string]string{"c": "credential"}}}, log)
			if err != nil {
				t.Fatal(err)
			}
			used, err := r.For(ports.Integration{Connector: "careless@1", TargetRef: "lab", ReadCredential: "c", WriteCredential: "c", CatalogDigest: catalog.Digest("careless@1")})
			if err != nil {
				t.Fatal(err)
			}
			requests = 0
			var got ports.Outcome
			func() {
				defer func() {
					if v := recover(); v != nil {
						t.Errorf("%s, %s: the panic reaches the caller", name, effect)
					}
				}()
				got = used.Invoke(t.Context(), ports.Invocation{Action: model.Action{Tool: tool.Name}})
			}()
			want := map[model.Effect]ports.Outcome{model.Read: x.read, model.Write: x.write}[effect]
			if got.Status != want.Status || got.Reason != want.Reason || got.ReceiptRef != want.ReceiptRef || (got.Result != nil) != (want.Status == ports.OutcomeSucceeded) || requests != x.sent {
				t.Errorf("%s, %s: %+v after %d requests, want %+v", name, effect, got, requests, want)
			}
		}
	}
	if got := out.String(); strings.Contains(got, "4711") || strings.Count(got, `"msg":"connector panic"`) != 4 {
		t.Errorf("log: %s", got)
	}
}

// A release without a connector still serves the others, as ADR 0010 says for
// a tool. A target that names no connector at all is a mistake.
func TestTargetOfUnknownConnector(t *testing.T) {
	c, err := NewCatalog(BuiltIn())
	if err != nil {
		t.Fatal(err)
	}
	kind := BuiltIn()[0].Kind
	target := Target{Origin: "https://target.example", RootCAs: x509.NewCertPool(), Networks: []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16")}, Credentials: map[string]string{"r": "read"}}
	later := target
	later.Connector, later.Settings = "notes@1", []byte(`{"shelves":["blue"]}`)
	var out bytes.Buffer
	r, err := NewRegistry(c, map[string]Target{"lab": target, "shelf": later}, slog.New(slog.NewJSONHandler(&out, nil)))
	if err != nil {
		t.Fatalf("the other connector does not start: %v", err)
	}
	if got := out.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, `"target":"shelf","connector":"notes@1"`) || strings.Contains(got, "blue") {
		t.Errorf("log: %s", got)
	}
	in := ports.Integration{Connector: kind, TargetRef: "lab", ReadCredential: "r", CatalogDigest: c.Digest(kind)}
	if !r.Enabled(in, "incident.get") {
		t.Error("the other connector is closed")
	}
	for _, named := range []string{kind, "notes@1"} {
		in.Connector, in.TargetRef, in.CatalogDigest = named, "shelf", c.Digest(named)
		if used, _ := r.For(in); r.Reaches(in) || r.Enabled(in, "incident.get") || used != ports.Connector(&r.disabled) {
			t.Errorf("an integration of %s uses it", named)
		}
		if c.Fits(named, "notes@1", nil) == nil {
			t.Errorf("admin apply accepts it for %s", named)
		}
	}
}
