package connectors

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	json "encoding/json/v2"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// careless is a connector with a mistake in one of its functions.
type careless struct {
	request func() (spec.Request, error)
	outcome func() ports.Outcome
}

// unwritable is a value that panics as soon as it becomes JSON.
type unwritable struct{}

func (unwritable) MarshalJSON() ([]byte, error) { panic("canary-4711 of a value") }

func (c careless) Lists(string, model.Arguments) bool                 { return true }
func (c careless) Request(ports.Invocation) (spec.Request, error)     { return c.request() }
func (c careless) Outcome(ports.Invocation, spec.Reply) ports.Outcome { return c.outcome() }

// A mistake in a connector never leaves a call open, never hides that a write
// may have happened, and hands no undeclared field to an agent.
func TestCarelessConnector(t *testing.T) {
	const operation = "0b9f7a52-3c1d-4e8f-9a6b-5d4c3b2a1f0e"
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
		"cut text":         {true, done(map[string]any{"words": 1, "state": "\xd0"}), spec.Failed(model.ReasonTargetInvalid), spec.Unknown(), 1},
		"no number":        {true, done(map[string]any{"words": math.NaN()}), spec.Failed(model.ReasonTargetInvalid), spec.Unknown(), 1},
		"broken value":     {true, done(map[string]any{"words": unwritable{}}), spec.Failed(model.ReasonTargetInvalid), spec.Unknown(), 1},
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
				got = used.Invoke(t.Context(), ports.Invocation{OperationID: uuid.MustParse(operation), Action: model.Action{Tool: tool.Name}})
			}()
			want := map[model.Effect]ports.Outcome{model.Read: x.read, model.Write: x.write}[effect]
			if got.Status != want.Status || got.Reason != want.Reason || got.ReceiptRef != want.ReceiptRef || (got.Result != nil) != (want.Status == ports.OutcomeSucceeded) || requests != x.sent {
				t.Errorf("%s, %s: %+v after %d requests, want %+v", name, effect, got, requests, want)
			}
		}
	}
	got := out.String()
	for _, tool := range []string{"x.get", "x.set"} {
		for _, step := range []string{"request", "outcome"} {
			if !strings.Contains(got, `"msg":"connector panic","connector":"careless@1","tool":"`+tool+`","step":"`+step+`","call_id":"`+operation+`"}`) {
				t.Errorf("no line for the %s of %s", step, tool)
			}
		}
	}
	if strings.Contains(got, "4711") || strings.Count(got, "\n") != 6 {
		t.Errorf("log: %s", got)
	}
}

// connect returns a connector for each named target. All of them are s.
func connect(t *testing.T, c spec.Connector, s *httptest.Server, names ...string) []ports.Connector {
	t.Helper()
	catalog, err := NewCatalog([]spec.Connector{c})
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	targets := map[string]Target{}
	for _, name := range names {
		targets[name] = Target{Connector: c.Kind, Origin: s.URL, RootCAs: roots, Networks: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Credentials: map[string]string{"c": "credential"}}
	}
	r, err := NewRegistry(catalog, targets, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	var out []ports.Connector
	for _, name := range names {
		used, err := r.For(ports.Integration{Connector: c.Kind, TargetRef: name, ReadCredential: "c", WriteCredential: "c", CatalogDigest: catalog.Digest(c.Kind)})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, used)
	}
	return out
}

// An answer without a result confirms nothing, also if the tool requires no
// field.
func TestAnswerWithoutResult(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer s.Close()
	for want, result := range map[ports.OutcomeStatus]map[string]any{ports.OutcomeFailed: nil, ports.OutcomeSucceeded: {}} {
		c := connector("careless@1", []ports.Tool{synthetic("x.get", 1)})
		c.Build = func([]byte) (spec.Exchange, error) {
			return careless{func() (spec.Request, error) { return spec.Request{Method: "GET", Path: "/a"}, nil },
				func() ports.Outcome { return ports.Outcome{Status: ports.OutcomeSucceeded, Result: result} }}, nil
		}
		got := connect(t, c, s, "lab")[0].Invoke(t.Context(), ports.Invocation{Action: model.Action{Tool: "x.get"}})
		if got.Status != want {
			t.Errorf("result %v: %+v", result, got)
		}
	}
}

// A connector that panicked still serves the next call.
func TestCallAfterPanic(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer s.Close()
	step := 0
	c := connector("careless@1", []ports.Tool{synthetic("x.get", 1)})
	c.Build = func([]byte) (spec.Exchange, error) {
		return careless{func() (spec.Request, error) {
			if step++; step == 1 {
				panic("in the request")
			}
			return spec.Request{Method: "GET", Path: "/a"}, nil
		}, func() ports.Outcome {
			if step == 2 {
				panic("in the outcome")
			}
			return ports.Outcome{Status: ports.OutcomeSucceeded, Result: map[string]any{"id": "a"}}
		}}, nil
	}
	used := connect(t, c, s, "lab")[0]
	for i, want := range []ports.OutcomeStatus{ports.OutcomeFailed, ports.OutcomeFailed, ports.OutcomeSucceeded} {
		done := make(chan ports.Outcome, 1)
		go func() {
			done <- used.Invoke(t.Context(), ports.Invocation{Action: model.Action{Tool: "x.get"}})
		}()
		select {
		case got := <-done:
			if got.Status != want {
				t.Errorf("call %d: %+v", i+1, got)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("call %d never ended", i+1)
		}
	}
}

// reuses is a connector that keeps its storage for the next call.
type reuses struct {
	body   []byte
	header map[string]string
	labels []string
	result map[string]any
}

// fill is what the next call does to the storage.
func (r *reuses) fill(text string) {
	copy(r.body, text)
	r.header["If-Match"], r.labels[0], r.result["id"] = text, text, text
}

func (r *reuses) Lists(string, model.Arguments) bool { return true }

func (r *reuses) Request(in ports.Invocation) (spec.Request, error) {
	if in.Action.Tool == "x.get" {
		return spec.Request{Method: "GET", Path: "/a"}, nil
	}
	return spec.Request{Method: "POST", Path: "/a", Body: r.body, Header: r.header}, nil
}

func (r *reuses) Outcome(ports.Invocation, spec.Reply) ports.Outcome {
	return ports.Outcome{Status: ports.OutcomeSucceeded, Result: r.result, ReceiptRef: "r-1"}
}

// What a connector returned does not change any more when it uses its storage
// again. Otherwise an approved write could leave with the content of another,
// and an agent could read the answer to another call.
func TestReturnedStorageIsCopied(t *testing.T) {
	labels := []string{""}
	own := &reuses{make([]byte, 5), map[string]string{}, labels, map[string]any{"labels": labels, "count": int64(1<<53 + 1)}}
	own.fill("first")
	var arrived string
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		arrived = r.Header.Get("If-Match") + " " + string(body)
	}))
	// The handshake comes after the request was described and before it is sent.
	s.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		own.fill("other")
		return nil, nil
	}}
	s.StartTLS()
	defer s.Close()
	reader, writer := synthetic("x.get", 1), synthetic("x.set", 1)
	writer.Effect, writer.MinimumDecision = model.Write, model.RequireApproval
	schema := []byte(`{"type":"object","properties":{"id":{"type":"string"},"labels":{"type":"array","items":{"type":"string"}},"count":{"type":"integer"}}}`)
	reader.OutputSchema, writer.OutputSchema = schema, schema
	c := connector("careless@1", []ports.Tool{reader, writer})
	c.Build = func([]byte) (spec.Exchange, error) { return own, nil }
	used := connect(t, c, s, "lab")[0]
	if o := used.Invoke(t.Context(), ports.Invocation{Action: model.Action{Tool: "x.set"}}); o.Status != ports.OutcomeSucceeded || arrived != "first first" {
		t.Errorf("the target got %q, outcome %+v", arrived, o)
	}
	o := used.Invoke(t.Context(), ports.Invocation{Action: model.Action{Tool: "x.get"}})
	own.fill("third")
	own.result["text"] = "canary-4711"
	// A large number keeps every digit.
	if got, err := json.Marshal(o.Result, json.Deterministic(true)); err != nil || string(got) != `{"count":9007199254740993,"id":"other","labels":["other"]}` {
		t.Errorf("the result became %s, error %v", got, err)
	}
}

// alone notices when two steps of its connector overlap. A value of a result
// takes part, because it is read when it becomes JSON.
type alone struct{ busy, overlaps *atomic.Int32 }

func (a alone) step() {
	if a.busy.Add(1) > 1 {
		a.overlaps.Add(1)
	}
	time.Sleep(time.Millisecond)
	a.busy.Add(-1)
}

func (a alone) MarshalJSON() ([]byte, error) { a.step(); return []byte(`"x"`), nil }

func (a alone) Lists(string, model.Arguments) bool { return true }

func (a alone) Request(ports.Invocation) (spec.Request, error) {
	a.step()
	return spec.Request{Method: "GET", Path: "/a"}, nil
}

func (a alone) Outcome(ports.Invocation, spec.Reply) ports.Outcome {
	a.step()
	return ports.Outcome{Status: ports.OutcomeSucceeded, Result: map[string]any{"id": a}}
}

// One connector never works for two calls at once, also not for two targets,
// because a package can share storage between them.
func TestOneStepAtATime(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer s.Close()
	a := alone{new(atomic.Int32), new(atomic.Int32)}
	c := connector("careless@1", []ports.Tool{synthetic("x.get", 1)})
	c.Build = func([]byte) (spec.Exchange, error) { return a, nil }
	used := connect(t, c, s, "lab", "other")
	var group sync.WaitGroup
	for worker := range 8 {
		group.Go(func() {
			for range 5 {
				if o := used[worker%2].Invoke(t.Context(), ports.Invocation{Action: model.Action{Tool: "x.get"}}); o.Status != ports.OutcomeSucceeded {
					t.Errorf("outcome %+v", o)
				}
			}
		})
	}
	group.Wait()
	if n := a.overlaps.Load(); n != 0 {
		t.Errorf("%d steps overlapped", n)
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
