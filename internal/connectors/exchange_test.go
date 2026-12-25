package connectors

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// The transcript holds every request of the ticket connector as the target sees
// it, and the outcome of every kind of answer and failure. A line with three
// dots stands for the same request as in "200 good". AEGIS_TRANSCRIPT=write
// writes the file again.
const transcript = "testdata/tickets.txt"

// plain shows the JSON values of a result as the client before M2 returned
// them, so its recording stays the reference.
func plain(result map[string]any) map[string]any {
	out := maps.Clone(result)
	for name, v := range out {
		raw := v.(jsontext.Value)
		out[name] = string(raw)
		if text, err := jsontext.AppendUnquote(nil, raw); err == nil {
			out[name] = string(text)
		}
	}
	return out
}

type answer struct {
	name string
	do   func(w http.ResponseWriter, body string)
}

func reply(status int, kind string) func(http.ResponseWriter, string) {
	return func(w http.ResponseWriter, body string) {
		if kind != "" {
			w.Header().Set("Content-Type", kind)
		}
		w.Header().Set("Location", "https://elsewhere.example/incidents/INC-1042")
		w.WriteHeader(status)
		if status != http.StatusNoContent && status != http.StatusNotModified {
			_, _ = io.WriteString(w, body)
		}
	}
}

func TestTicketExchange(t *testing.T) {
	operation := uuid.MustParse("7b1f5a4e-6c1d-4f0a-9a55-0c6a4b1d2e3f")
	calls := []ports.Invocation{
		{OperationID: operation, Action: model.Action{Tool: tickets.GetTool, Effect: model.Read, Args: tickets.Get{IncidentID: "INC-1042"}}},
		{OperationID: operation, Action: model.Action{Tool: tickets.CloseTool, Effect: model.Write, Args: tickets.Close{IncidentID: "INC-1042", ExpectedVersion: 7, Resolution: "resolved"}}},
		{OperationID: operation, Action: model.Action{Tool: tickets.GetTool, Effect: model.Read, Args: tickets.Close{IncidentID: "INC-1042", ExpectedVersion: 7, Resolution: "resolved"}}},
		{OperationID: operation, Action: model.Action{Tool: tickets.CloseTool, Effect: model.Write, Args: tickets.Get{IncidentID: "INC-1042"}}},
		{OperationID: operation, Action: model.Action{Tool: "incident.purge", Effect: model.Write, Args: tickets.Get{IncidentID: "INC-1042"}}},
	}
	good := `{"incident_id":"INC-1042","status":"closed","version":8,"receipt_ref":"rcpt-0123456789"}`
	bodies := []struct{ name, body string }{
		{"good", good},
		{"open", strings.Replace(good, "closed", "open", 1)},
		{"no receipt", strings.Replace(good, `,"receipt_ref":"rcpt-0123456789"`, "", 1)},
		{"bad receipt", strings.Replace(good, "rcpt-0123456789", "a b", 1)},
		{"old version", strings.Replace(good, "8", "7", 1)},
		{"version 0", strings.Replace(good, "8", "0", 1)},
		{"other incident", strings.Replace(good, "1042", "1043", 1)},
		{"other status", strings.Replace(good, "closed", "gone", 1)},
		{"more members", strings.Replace(good, "{", `{"reporter_note":"secret text",`, 1)},
		{"repeated member", strings.Replace(good, "{", `{"status":"open",`, 1)},
		{"cut", good[:20]},
		{"empty", ""},
		{"64 KiB", `{"pad":"` + strings.Repeat("a", 64<<10-len(good)-len(`{"pad":"",`)+1) + `",` + good[1:]},
		{"oversized", `{"pad":"` + strings.Repeat("a", 64<<10) + `",` + good[1:]},
	}
	statuses := []int{200, 201, 202, 204, 301, 302, 304, 307, 400, 401, 403, 404, 408, 409, 410, 412, 413, 415, 422, 428, 429, 500, 502, 503, 504}
	var answers []answer
	for _, status := range statuses {
		answers = append(answers, answer{fmt.Sprintf("%d good", status), reply(status, "application/json")})
	}
	for _, kind := range []string{"", "text/html", "application/json; charset=utf-8", "application/problem+json", "%%"} {
		answers = append(answers, answer{fmt.Sprintf("200 good as %q", kind), reply(200, kind)})
	}
	for _, b := range bodies[1:] {
		answers = append(answers, answer{"200 " + b.name, func(w http.ResponseWriter, _ string) { reply(200, "application/json")(w, b.body) }})
	}
	answers = append(answers,
		answer{"connection closed without an answer", func(http.ResponseWriter, string) { panic(http.ErrAbortHandler) }},
		answer{"connection closed inside the body", func(w http.ResponseWriter, body string) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "4096")
			_, _ = io.WriteString(w, body)
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}},
		answer{"large headers", func(w http.ResponseWriter, body string) {
			w.Header().Set("X-Pad", strings.Repeat("a", 32<<10))
			reply(200, "application/json")(w, body)
		}})

	catalog, err := NewCatalog(BuiltIn())
	if err != nil {
		t.Fatal(err)
	}
	type result struct{ key, outcome, requests string }
	var mu sync.Mutex
	var results []result
	run := func(key string, target Target, in ports.Integration, call ports.Invocation, requests func() string) {
		r, err := NewRegistry(catalog, map[string]Target{"lab": target}, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Errorf("%s: %v", key, err)
			return
		}
		c, err := r.For(in)
		if err != nil {
			t.Errorf("%s: %v", key, err)
			return
		}
		o := c.Invoke(context.Background(), call)
		mu.Lock()
		defer mu.Unlock()
		results = append(results, result{key, fmt.Sprintf("  outcome %d %s %v %q\n", o.Status, o.Reason, plain(o.Result), o.ReceiptRef), requests()})
	}
	loopback := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	integration := ports.Integration{Connector: tickets.Connector.Kind, TargetRef: "lab", ReadCredential: "reader", WriteCredential: "closer", CatalogDigest: catalog.Digest(tickets.Connector.Kind)}
	serve := func(a answer) (Target, func() string, func()) {
		var lock sync.Mutex
		var seen bytes.Buffer
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			lock.Lock()
			fmt.Fprintf(&seen, "  %s %s %s host %v close %v length %d transfer %v body %q\n", r.Method, r.RequestURI, r.Proto, r.Host != "", r.Close, r.ContentLength, r.TransferEncoding, body)
			names := []string{}
			for name := range r.Header {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				fmt.Fprintf(&seen, "    %s: %q\n", name, r.Header[name])
			}
			lock.Unlock()
			a.do(w, good)
		}))
		s.Config.ErrorLog = log.New(io.Discard, "", 0)
		s.StartTLS()
		roots := x509.NewCertPool()
		roots.AddCert(s.Certificate())
		return Target{Origin: s.URL, RootCAs: roots, Networks: loopback, Credentials: map[string]string{"reader": "read-credential", "closer": "write-credential"}},
			func() string { lock.Lock(); defer lock.Unlock(); return seen.String() }, s.Close
	}

	var group sync.WaitGroup
	slots := make(chan struct{}, 8)
	each := func(f func()) {
		group.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			f()
		})
	}
	for _, a := range answers {
		for _, call := range calls[:2] {
			each(func() {
				target, seen, stop := serve(a)
				defer stop()
				run(call.Action.Tool+": "+a.name, target, integration, call, seen)
			})
		}
	}
	fine := answers[0]
	for i, call := range calls[2:] {
		each(func() {
			target, seen, stop := serve(fine)
			defer stop()
			run(fmt.Sprintf("mismatched call %d", i+1), target, integration, call, seen)
		})
	}
	for _, call := range calls[:2] {
		tool := call.Action.Tool
		variant := func(name string, change func(*Target, *ports.Integration)) {
			each(func() {
				target, seen, stop := serve(fine)
				defer stop()
				in := integration
				change(&target, &in)
				run(tool+": "+name, target, in, call, seen)
			})
		}
		variant("no credentials", func(_ *Target, in *ports.Integration) { in.ReadCredential, in.WriteCredential = "", "" })
		variant("credential that the target lacks", func(_ *Target, in *ports.Integration) { in.ReadCredential, in.WriteCredential = "other", "other" })
		variant("read credential only", func(_ *Target, in *ports.Integration) { in.WriteCredential = "" })
		variant("write credential only", func(_ *Target, in *ports.Integration) { in.ReadCredential = "" })
		variant("disabled connector", func(_ *Target, in *ports.Integration) { in.Connector = DisabledKind })
		variant("unknown connector", func(_ *Target, in *ports.Integration) { in.Connector = "tickets@2" })
		variant("unknown target", func(_ *Target, in *ports.Integration) { in.TargetRef = "elsewhere" })
		variant("other network", func(x *Target, _ *ports.Integration) {
			x.Networks = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
		})
		variant("untrusted certificate", func(x *Target, _ *ports.Integration) { x.RootCAs = x509.NewCertPool() })
		variant("nobody listens", func(x *Target, _ *ports.Integration) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Error(err)
				return
			}
			x.Origin = "https://" + l.Addr().String()
			_ = l.Close()
		})
		variant("unknown name", func(x *Target, _ *ports.Integration) { x.Origin = "https://nowhere.invalid" })
		// These two last as long as the time limit of a call.
		each(func() {
			stopped := make(chan struct{})
			target, seen, stop := serve(answer{"", func(http.ResponseWriter, string) { <-stopped }})
			defer stop()
			defer close(stopped)
			begin := time.Now()
			run(tool+": no answer in time", target, integration, call, seen)
			if d := time.Since(begin); d < 4500*time.Millisecond || d > 7*time.Second {
				t.Errorf("%s waited %s", tool, d)
			}
		})
		each(func() {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = l.Close() }()
			target, _, stop := serve(fine)
			stop()
			target.Origin = "https://" + l.Addr().String()
			run(tool+": no TLS handshake", target, integration, call, func() string { return "" })
		})
	}
	group.Wait()

	slices.SortFunc(results, func(a, b result) int { return strings.Compare(a.key, b.key) })
	usual := map[string]string{}
	for _, r := range results {
		if tool, found := strings.CutSuffix(r.key, ": 200 good"); found {
			usual[tool] = r.requests
		}
	}
	var got strings.Builder
	for i, r := range results {
		if i > 0 && results[i-1].key == r.key {
			t.Errorf("%s ran twice", r.key)
		}
		tool, answer, _ := strings.Cut(r.key, ": ")
		if r.requests != "" && r.requests == usual[tool] && answer != "200 good" {
			r.requests = "  ...\n"
		}
		got.WriteString(r.key + "\n" + r.outcome + r.requests)
	}
	if os.Getenv("AEGIS_TRANSCRIPT") == "write" {
		if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(transcript, []byte(got.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(transcript)
	if err != nil {
		t.Fatal(err)
	}
	a, b := strings.Split(string(want), "\n"), strings.Split(got.String(), "\n")
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			t.Fatalf("line %d is %q, was %q", i+1, b[i], a[i])
		}
	}
	if len(a) != len(b) {
		t.Errorf("%d lines, were %d", len(b), len(a))
	}
}
