package outbound

import (
	"context"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}

func address(s *httptest.Server) Address {
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	return Address{Origin: s.URL, RootCAs: roots, Networks: loopback}
}

var (
	read  = spec.Request{Method: "GET", Path: "/things/1"}
	write = spec.Request{Method: "POST", Path: "/things/1", Body: []byte(`{}`)}
)

func send(t *testing.T, a Address, effect model.Effect, r spec.Request) (spec.Reply, *ports.Outcome) {
	t.Helper()
	c, err := New(a)
	if err != nil {
		t.Fatal(err)
	}
	return c.Send(context.Background(), effect, "credential", r)
}

// A redirect with the credential would hand it to another origin.
func TestRedirectIsNotFollowed(t *testing.T) {
	var reached atomic.Int32
	trap := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer trap.Close()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, trap.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	for effect, r := range map[model.Effect]spec.Request{model.Read: read, model.Write: write} {
		if reply, failure := send(t, address(s), effect, r); failure != nil || reply.Status != 307 || reply.Body != nil {
			t.Errorf("%s: %+v %+v", effect, reply, failure)
		}
	}
	if reached.Load() != 0 {
		t.Error("a redirect was followed")
	}
}

// A connector cannot replace the credential, and what cannot be judged or means
// another object is never sent.
func TestRequestRules(t *testing.T) {
	var reached atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		if r.Header.Get("Authorization") != "Bearer credential" || len(r.Header.Values("Authorization")) != 1 {
			t.Errorf("credential: %q", r.Header.Values("Authorization"))
		}
	}))
	defer s.Close()
	own := read
	own.Header = map[string]string{"authorization": "Bearer other", "Accept": "text/html"}
	if _, failure := send(t, address(s), model.Read, own); failure != nil || reached.Load() != 1 {
		t.Errorf("own header: %+v", failure)
	}
	for name, c := range map[string]struct {
		effect model.Effect
		r      spec.Request
	}{
		"write as GET":         {model.Write, spec.Request{Method: "GET", Path: "/a", Body: []byte("x")}},
		"read as POST":         {model.Read, spec.Request{Method: "POST", Path: "/a"}},
		"read with a body":     {model.Read, spec.Request{Method: "GET", Path: "/a", Body: []byte("x")}},
		"no effect":            {"", write},
		"no path":              {model.Read, spec.Request{Method: "GET"}},
		"relative path":        {model.Read, spec.Request{Method: "GET", Path: "a"}},
		"parent":               {model.Read, spec.Request{Method: "GET", Path: "/a/../b"}},
		"empty part":           {model.Read, spec.Request{Method: "GET", Path: "/a//b"}},
		"parent and semicolon": {model.Read, spec.Request{Method: "GET", Path: "/a/..;/b"}},
		"backslash":            {model.Read, spec.Request{Method: "GET", Path: `/a/..\b`}},
		"query":                {model.Read, spec.Request{Method: "GET", Path: "/a?state=open"}},
		"fragment":             {model.Read, spec.Request{Method: "GET", Path: "/a#b"}},
		"escaped already":      {model.Read, spec.Request{Method: "GET", Path: "/a/b%2Fc"}},
		"control character":    {model.Read, spec.Request{Method: "GET", Path: "/a/..\x00/b"}},
		"CONNECT":              {model.Write, spec.Request{Method: "CONNECT", Path: "/a", Body: []byte("x")}},
		"TRACE":                {model.Write, spec.Request{Method: "TRACE", Path: "/a", Body: []byte("x")}},
		"lower case":           {model.Write, spec.Request{Method: "get", Path: "/a", Body: []byte("x")}},
		"no method":            {model.Write, spec.Request{Path: "/a", Body: []byte("x")}},
		"write without a body": {model.Write, spec.Request{Method: "DELETE", Path: "/a"}},
		"write that waits":     {model.Write, spec.Request{Method: "POST", Path: "/a", Body: []byte("x"), Header: map[string]string{"expect": "100-continue"}}},
		"other connection":     {model.Read, spec.Request{Method: "GET", Path: "/a", Header: map[string]string{"Upgrade": "h2c"}}},
		"connection header":    {model.Read, spec.Request{Method: "GET", Path: "/a", Header: map[string]string{"connection": "X-Operation"}}},
		"TE":                   {model.Read, spec.Request{Method: "GET", Path: "/a", Header: map[string]string{"TE": "trailers"}}},
		"trailer":              {model.Write, spec.Request{Method: "POST", Path: "/a", Body: []byte("x"), Header: map[string]string{"trailer": "X-Operation"}}},
		"transfer encoding":    {model.Write, spec.Request{Method: "POST", Path: "/a", Body: []byte("x"), Header: map[string]string{"transfer-encoding": "gzip"}}},
	} {
		if _, failure := send(t, address(s), c.effect, c.r); failure == nil || failure.Status != ports.OutcomeFailed {
			t.Errorf("%s: %+v", name, failure)
		}
	}
	if reached.Load() != 1 {
		t.Errorf("%d requests", reached.Load())
	}
}

// Neither an environment proxy nor another network may receive a request.
func TestDestination(t *testing.T) {
	var reached atomic.Int32
	count := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) })
	s := httptest.NewTLSServer(count)
	defer s.Close()
	for name, networks := range map[string][]netip.Prefix{"other": {netip.MustParsePrefix("10.0.0.0/8")}, "IPv6 only": {netip.MustParsePrefix("::/1")}} {
		x := address(s)
		x.Networks = networks
		for effect, r := range map[model.Effect]spec.Request{model.Read: read, model.Write: write} {
			if _, failure := send(t, x, effect, r); failure == nil || failure.Status != ports.OutcomeFailed || failure.Reason != model.ReasonTargetUnavailable {
				t.Errorf("%s %s: %+v", name, effect, failure)
			}
		}
	}
	x := address(s)
	x.RootCAs = x509.NewCertPool()
	if _, failure := send(t, x, model.Write, write); failure == nil || failure.Status != ports.OutcomeFailed {
		t.Errorf("untrusted certificate: %+v", failure)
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
		x := address(s)
		x.Origin = origin
		if _, err := New(x); err == nil {
			t.Errorf("origin %q is accepted", origin)
		}
	}
	for name, change := range map[string]func(*Address){"no trusted issuer": func(a *Address) { a.RootCAs = nil }, "no network": func(a *Address) { a.Networks = nil }} {
		x := address(s)
		change(&x)
		if _, err := New(x); err == nil {
			t.Errorf("a target with %s is accepted", name)
		}
	}
	// The standard proxy settings are read once and never apply to loopback, so
	// a request cannot show this.
	c, err := New(address(s))
	if err != nil {
		t.Fatal(err)
	}
	if c.http.Transport.(*http.Transport).Proxy != nil {
		t.Error("a proxy could receive the credential")
	}
}

// Go resends a request after a reused connection breaks. A call must not.
func TestBrokenConnectionIsNotRetried(t *testing.T) {
	var seen atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if seen.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{}`)
			return
		}
		panic(http.ErrAbortHandler)
	}))
	defer s.Close()
	c, err := New(address(s))
	if err != nil {
		t.Fatal(err)
	}
	if reply, failure := c.Send(context.Background(), model.Read, "credential", read); failure != nil || string(reply.Body) != "{}" {
		t.Fatalf("setup: %+v %+v", reply, failure)
	}
	if _, failure := c.Send(context.Background(), model.Read, "credential", read); failure == nil || failure.Status != ports.OutcomeFailed || seen.Load() != 2 {
		t.Errorf("read: %+v after %d requests", failure, seen.Load())
	}
	if _, failure := c.Send(context.Background(), model.Write, "credential", write); failure == nil || failure.Status != ports.OutcomeUnknown || seen.Load() != 3 {
		t.Errorf("write: %+v after %d requests", failure, seen.Load())
	}
}

// The transport repeats a request over HTTP/2 if the target refuses the stream.
// So a target cannot choose HTTP/2.
func TestTargetWithHTTP2(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.ProtoMajor != 1 {
			t.Errorf("a request came over %s", r.Proto)
		}
	}))
	s.EnableHTTP2 = true
	s.StartTLS()
	defer s.Close()
	for effect, r := range map[model.Effect]spec.Request{model.Read: read, model.Write: write} {
		requests.Store(0)
		if _, failure := send(t, address(s), effect, r); failure != nil || requests.Load() != 1 {
			t.Errorf("%s: %d requests, %+v", effect, requests.Load(), failure)
		}
	}
}
