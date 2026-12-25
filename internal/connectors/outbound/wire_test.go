package outbound

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// slowConn returns from its first write after the handshake only when it is
// released, although the bytes have left.
type slowConn struct {
	net.Conn
	ready    *atomic.Bool
	released chan struct{}
}

func (c slowConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if c.ready.Load() {
		<-c.released
	}
	return n, err
}

// A target can act on the headers alone. If its answer then breaks before the
// transport has started the body, the write has still left this process.
func TestBrokenAnswerBeforeTheBody(t *testing.T) {
	var acted atomic.Int32
	s := httptest.NewUnstartedServer(nil)
	s.StartTLS()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: s.TLS.Certificates})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	a := address(s)
	a.Origin = "https://" + listener.Addr().String()
	s.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			var got []byte
			for part := make([]byte, 4096); !strings.Contains(string(got), "\r\n\r\n"); {
				n, err := c.Read(part)
				if err != nil {
					break
				}
				got = append(got, part[:n]...)
			}
			if strings.HasPrefix(string(got), "POST /things/1 ") {
				acted.Add(1)
			}
			_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")
			_ = c.Close()
		}
	}()
	c, err := New(a)
	if err != nil {
		t.Fatal(err)
	}
	var ready atomic.Bool
	released := make(chan struct{})
	transport := c.http.Transport.(*http.Transport)
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		return slowConn{conn, &ready, released}, err
	}
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{TLSHandshakeDone: func(tls.ConnectionState, error) { ready.Store(true) }})
	_, failure := c.Send(ctx, model.Write, "credential", write)
	close(released)
	if acted.Load() != 1 || failure == nil || failure.Status != ports.OutcomeUnknown {
		t.Errorf("the target acted %d times, the outcome is %+v", acted.Load(), failure)
	}
}

// A target can also answer before it has read anything. The transport may then
// still be about to write the request, so nobody can say that nothing left.
func TestAnswerBeforeTheRequest(t *testing.T) {
	s := httptest.NewUnstartedServer(nil)
	s.StartTLS()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: s.TLS.Certificates})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	a := address(s)
	a.Origin = "https://" + listener.Addr().String()
	s.Close()
	writing, released := make(chan struct{}), make(chan struct{})
	go func() {
		c, err := listener.Accept()
		if err != nil || c.(*tls.Conn).Handshake() != nil {
			return
		}
		<-writing
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")
		_ = c.Close()
	}()
	c, err := New(a)
	if err != nil {
		t.Fatal(err)
	}
	var first sync.Once
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{WroteHeaderField: func(string, []string) {
		first.Do(func() { close(writing); <-released })
	}})
	_, failure := c.Send(ctx, model.Write, "credential", write)
	close(released)
	if failure == nil || failure.Status != ports.OutcomeUnknown {
		t.Errorf("the outcome is %+v", failure)
	}
}

// brokenConn refuses every write after the handshake, as a connection does
// that the target has just closed.
type brokenConn struct {
	net.Conn
	ready *atomic.Bool
}

func (c brokenConn) Write(p []byte) (int, error) {
	if c.ready.Load() {
		return 0, errors.New("the target closed the connection")
	}
	return c.Conn.Write(p)
}

// If the target closes the connection right after the handshake, nothing has
// left. A write that is called unknown there needs a person for nothing.
func TestClosedAfterTheHandshake(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a request arrived") }))
	defer s.Close()
	c, err := New(address(s))
	if err != nil {
		t.Fatal(err)
	}
	var ready atomic.Bool
	transport := c.http.Transport.(*http.Transport)
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		return brokenConn{conn, &ready}, err
	}
	for _, method := range writes {
		ready.Store(false)
		ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{TLSHandshakeDone: func(tls.ConnectionState, error) { ready.Store(true) }})
		request := write
		request.Method = method
		if _, failure := c.Send(ctx, model.Write, "credential", request); failure == nil || failure.Status != ports.OutcomeFailed || failure.Reason != model.ReasonTargetUnavailable {
			t.Errorf("%s: the outcome is %+v", method, failure)
		}
	}
}

// resolve answers every question for an IPv4 address with the next list, and
// counts the questions.
func resolve(t *testing.T, answers ...[]string) *atomic.Int32 {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	go func() {
		buffer := make([]byte, 1500)
		for {
			n, from, err := c.ReadFrom(buffer)
			if err != nil {
				return
			}
			question := buffer[:n]
			end := 12 // The name starts here and ends with an empty label.
			for question[end] != 0 {
				end += int(question[end]) + 1
			}
			end += 5
			var found []string
			if binary.BigEndian.Uint16(question[end-4:]) == 1 {
				found = answers[min(int(asked.Add(1)), len(answers))-1]
			}
			out := append([]byte{question[0], question[1], 0x81, 0x80, 0, 1, 0, byte(len(found)), 0, 0, 0, 0}, question[12:end]...)
			for _, ip := range found {
				four := netip.MustParseAddr(ip).As4()
				out = append(append(out, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4), four[:]...)
			}
			_, _ = c.WriteTo(out, from)
		}
	}()
	before := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", c.LocalAddr().String())
	}}
	t.Cleanup(func() { net.DefaultResolver = before; _ = c.Close() })
	return &asked
}

// The address that was approved is the one that is dialed, every address of a
// name must be approved, and the certificate must be for that name.
func TestNamedDestination(t *testing.T) {
	var reached atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer s.Close()
	port := s.URL[strings.LastIndex(s.URL, ":"):]
	for name, x := range map[string]struct {
		host    string // The certificate of httptest is for example.com.
		answers [][]string
		asked   int32
		reached int32
	}{
		"approved":                    {"example.com", [][]string{{"127.0.0.1"}}, 1, 1},
		"another address next time":   {"example.com", [][]string{{"127.0.0.1"}, {"127.0.0.2"}}, 1, 1},
		"a second address elsewhere":  {"example.com", [][]string{{"127.0.0.1", "10.0.0.9"}}, 1, 0},
		"certificate of another name": {"elsewhere.test", [][]string{{"127.0.0.1"}}, 1, 0},
	} {
		reached.Store(0)
		asked := resolve(t, x.answers...)
		a := address(s)
		a.Origin = "https://" + x.host + port
		_, failure := send(t, a, model.Write, write)
		if reached.Load() != x.reached || asked.Load() != x.asked || (failure == nil) != (x.reached == 1) || (failure != nil && failure.Status != ports.OutcomeFailed) {
			t.Errorf("%s: %+v after %d questions and %d requests", name, failure, asked.Load(), reached.Load())
		}
	}
}

// An old version of TLS gets nothing.
func TestOldTLS(t *testing.T) {
	var reached atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	s.TLS = &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}
	s.StartTLS()
	defer s.Close()
	if _, failure := send(t, address(s), model.Write, write); failure == nil || failure.Status != ports.OutcomeFailed || reached.Load() != 0 {
		t.Errorf("%+v after %d requests", failure, reached.Load())
	}
}

// A connector gets a body only with 200, only as JSON and only within the
// limit.
func TestReplyBody(t *testing.T) {
	for name, x := range map[string]struct {
		status int
		kind   string
		size   int
		handed bool
	}{
		"200": {200, "application/json; charset=utf-8", 2, true}, "201": {201, "application/json", 2, false}, "404": {404, "application/json", 2, false},
		"text": {200, "text/plain", 2, false}, "no type": {200, "", 2, false},
		"limit": {200, "application/json", ResponseLimit, true}, "over the limit": {200, "application/json", ResponseLimit + 1, false},
	} {
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header()["Content-Type"] = []string{x.kind}
			w.WriteHeader(x.status)
			_, _ = io.WriteString(w, strings.Repeat(" ", x.size))
		}))
		reply, failure := send(t, address(s), model.Write, write)
		s.Close()
		if failure != nil || reply.Status != x.status || (reply.Body != nil) != x.handed || (x.handed && len(reply.Body) != x.size) {
			t.Errorf("%s: %d with %d bytes, %+v", name, reply.Status, len(reply.Body), failure)
		}
	}
}
