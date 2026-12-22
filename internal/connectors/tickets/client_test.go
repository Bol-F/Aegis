package tickets

import (
	"context"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}

func target(s *httptest.Server) Target {
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	return Target{Origin: s.URL, RootCAs: roots, Networks: loopback, ReadCredential: "read-credential", WriteCredential: "write-credential"}
}

func invoke(t *testing.T, target Target, tool string, args model.Arguments) ports.Outcome {
	t.Helper()
	c, err := New(target)
	if err != nil {
		t.Fatal(err)
	}
	return c.Invoke(context.Background(), ports.Invocation{OperationID: uuid.New(), Action: model.Action{Tool: tool, Args: args}})
}

var (
	read  = Get{IncidentID: "INC-1042"}
	write = Close{IncidentID: "INC-1042", ExpectedVersion: 7, Resolution: "resolved"}
)

// A redirect with the credential would hand it to another origin.
func TestRedirectIsNotFollowed(t *testing.T) {
	var reached atomic.Int32
	trap := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer trap.Close()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, trap.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	if o := invoke(t, target(s), GetTool, read); o.Status != ports.OutcomeFailed || o.Reason != model.ReasonTargetRejected {
		t.Errorf("read: %+v", o)
	}
	if o := invoke(t, target(s), CloseTool, write); o.Status != ports.OutcomeUnknown {
		t.Errorf("write: %+v", o)
	}
	if reached.Load() != 0 {
		t.Error("a redirect was followed")
	}
}

// Neither an environment proxy nor another network may receive a request.
func TestDestination(t *testing.T) {
	var reached atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer s.Close()
	for name, networks := range map[string][]netip.Prefix{"other": {netip.MustParsePrefix("10.0.0.0/8")}, "IPv6 only": {netip.MustParsePrefix("::/1")}} {
		x := target(s)
		x.Networks = networks
		for tool, args := range map[string]model.Arguments{GetTool: read, CloseTool: write} {
			if o := invoke(t, x, tool, args); o.Status != ports.OutcomeFailed || o.Reason != model.ReasonTargetUnavailable {
				t.Errorf("%s %s: %+v", name, tool, o)
			}
		}
	}
	x := target(s)
	x.RootCAs = x509.NewCertPool()
	if o := invoke(t, x, CloseTool, write); o.Status != ports.OutcomeFailed {
		t.Errorf("untrusted certificate: %+v", o)
	}
	if reached.Load() != 0 {
		t.Error("an unapproved destination was contacted")
	}
	for _, ip := range []string{"169.254.169.254", "::ffff:169.254.169.254", "fe80::1", "224.0.0.1", "0.0.0.0", "::"} {
		if approved([]netip.Prefix{netip.MustParsePrefix("0.0.0.0/1"), netip.MustParsePrefix("128.0.0.0/1"), netip.MustParsePrefix("::/0")}, netip.MustParseAddr(ip)) {
			t.Errorf("%s is approved", ip)
		}
	}
	for _, origin := range []string{"http://a.example", "https://a.example/", "https://user@a.example", "https://a.example?x", "", "https://"} {
		x.Origin = origin
		if _, err := New(x); err == nil {
			t.Errorf("origin %q is accepted", origin)
		}
	}
}

// What a close may report, given each kind of answer.
func TestCloseOutcomes(t *testing.T) {
	good := `{"incident_id":"INC-1042","status":"closed","version":8,"receipt_ref":"rcpt-0123456789"}`
	cases := []struct {
		name   string
		status int
		body   string
		want   ports.OutcomeStatus
	}{
		{"receipt", 200, good, ports.OutcomeSucceeded},
		{"no receipt", 200, strings.Replace(good, `,"receipt_ref":"rcpt-0123456789"`, "", 1), ports.OutcomeUnknown},
		{"still open", 200, strings.Replace(good, "closed", "open", 1), ports.OutcomeUnknown},
		{"old version", 200, strings.Replace(good, "8", "7", 1), ports.OutcomeUnknown},
		{"other incident", 200, strings.Replace(good, "1042", "1043", 1), ports.OutcomeUnknown},
		{"cut short", 200, good[:20], ports.OutcomeUnknown},
		{"oversized", 200, `{"pad":"` + strings.Repeat("a", ResponseLimit) + `"}`, ports.OutcomeUnknown},
		{"accepted", 202, good, ports.OutcomeUnknown},
		{"conflict", 409, "", ports.OutcomeUnknown},
		{"throttled", 429, "", ports.OutcomeUnknown},
		{"server error", 500, "", ports.OutcomeUnknown},
		{"stale version", 412, "", ports.OutcomeFailed},
		{"refused", 403, "", ports.OutcomeFailed},
		{"missing", 404, "", ports.OutcomeFailed},
	}
	for _, c := range cases {
		var seen atomic.Int32
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen.Add(1)
			body, _ := io.ReadAll(r.Body)
			if r.Header.Get("Authorization") != "Bearer write-credential" || r.Header.Get("If-Match") != `"7"` || r.Header.Get("Idempotency-Key") == "" || string(body) != `{"resolution":"resolved"}` {
				t.Errorf("%s: request %v %s", c.name, r.Header, body)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}))
		o := invoke(t, target(s), CloseTool, write)
		if o.Status != c.want || (o.Status == ports.OutcomeSucceeded) != (o.ReceiptRef != "") || (o.Status != ports.OutcomeSucceeded && o.Result != nil) {
			t.Errorf("%s: %+v", c.name, o)
		}
		if seen.Load() != 1 {
			t.Errorf("%s: %d requests", c.name, seen.Load())
		}
		s.Close()
	}
}

// Go resends a request after a reused connection breaks. A call must not.
func TestBrokenConnectionIsNotRetried(t *testing.T) {
	var seen atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if seen.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"incident_id":"INC-1042","status":"open","version":7}`)
			return
		}
		panic(http.ErrAbortHandler)
	}))
	defer s.Close()
	c, err := New(target(s))
	if err != nil {
		t.Fatal(err)
	}
	send := func(tool string, args model.Arguments) ports.Outcome {
		return c.Invoke(context.Background(), ports.Invocation{OperationID: uuid.New(), Action: model.Action{Tool: tool, Args: args}})
	}
	if o := send(GetTool, read); o.Status != ports.OutcomeSucceeded {
		t.Fatalf("setup: %+v", o)
	}
	if o := send(GetTool, read); o.Status != ports.OutcomeFailed || seen.Load() != 2 {
		t.Errorf("read: %+v after %d requests", o, seen.Load())
	}
	if o := send(CloseTool, write); o.Status != ports.OutcomeUnknown || seen.Load() != 3 {
		t.Errorf("write: %+v after %d requests", o, seen.Load())
	}
}
