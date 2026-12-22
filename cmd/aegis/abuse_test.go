package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/tests/fixtures/tickets"
)

// These tests cover what someone without a credential, or someone who just
// lost one, can still do to the running process.

// A client that never sends its body holds no capacity for others.
func TestStalledBodies(t *testing.T) {
	p := newProtocol(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := p.app.server(ListenerConfig{}, p.app.agent)
	go func() { _ = server.Serve(l) }()
	t.Cleanup(func() { _ = server.Close() })
	open := func(path, extra string) net.Conn {
		conn, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if _, err := io.WriteString(conn, "POST "+path+" HTTP/1.1\r\nHost: "+agentHost+"\r\nContent-Type: application/json\r\nContent-Length: 100\r\n"+extra+"\r\n"); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	token := p.token()
	var wait sync.WaitGroup
	for i := range 2 * outerLimit {
		conn := open([]string{"/v1/calls", "/mcp"}[i%2], "")
		wait.Go(func() {
			// The body never comes, and the answer does not wait for long.
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if res, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil || res.StatusCode != 401 {
				t.Errorf("stalled request: %v %v", res, err)
			}
		})
	}
	wait.Wait()
	if r := p.call(closeBody); r.status != 403 || r.json["state"] != "denied" {
		t.Fatalf("another agent: %d %s", r.status, r.body)
	}

	// An agent that stalls holds none of the shared slots.
	conn := open("/v1/calls", "Authorization: Bearer "+p.secret(fileAgentToken)+"\r\n")
	for i := range 2 * p.config.Limits.Concurrent {
		if i%2 == 0 {
			open("/v1/calls", "Authorization: Bearer "+p.secret(fileAgentToken)+"\r\n")
		} else {
			open("/mcp", "Authorization: Bearer "+token+"\r\n")
		}
	}
	time.Sleep(200 * time.Millisecond)
	if r := p.call(closeBody); r.status != 403 || r.json["state"] != "denied" {
		t.Errorf("while an agent stalls: %d %s", r.status, r.body)
	}
	if r := p.read(p.token()); r.status != 200 {
		t.Errorf("MCP while an agent stalls: %d %s", r.status, r.body)
	}
	started := time.Now()
	_ = conn.SetReadDeadline(started.Add(8 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || res.StatusCode != 400 || time.Since(started) > 5*time.Second {
		t.Errorf("a stalled agent: %v %v after %s", res, err, time.Since(started))
	}

	// The body deadline must not cancel a call that takes longer than it. A
	// cancelled call would not wait for the target's own timeout.
	if err := p.tickets.SetFault(tickets.FaultTimeout, 1); err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequest(http.MethodPost, "http://"+l.Addr().String()+"/v1/calls", strings.NewReader(getBody))
	if err != nil {
		t.Fatal(err)
	}
	r.Host = agentHost
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+p.secret(fileAgentToken))
	r.Header.Set("Idempotency-Key", "0b9f7a52-3c1d-4e8f-9a6b-5d4c3b2a1f0e")
	slow, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = slow.Body.Close() }()
	if body, _ := io.ReadAll(slow.Body); slow.StatusCode != 504 || !strings.Contains(string(body), "target_timeout") {
		t.Errorf("a slow target: %d %s", slow.StatusCode, body)
	}
}

// Anonymous sign-in requests cannot push out the attempt of a person.
func TestSignInFlood(t *testing.T) {
	c := newConnected(t)
	location, cookie := c.begin()
	callback, err := c.issuer.SignIn(location, "lab-operator")
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	for range 4 {
		wait.Go(func() {
			for range 1200 {
				c.manage("GET", "/auth/login", "")
			}
		})
	}
	wait.Wait()
	if r := c.finish(callback, cookie); r.status != 302 || r.header.Get("Location") != "/" {
		t.Errorf("the person's sign-in: %d %q", r.status, r.header.Get("Location"))
	}
}

// One agent whose target hangs cannot use up the target capacity of the others.
func TestHangingTarget(t *testing.T) {
	c := newConnected(t)
	otto := c.as("lab-operator")
	made := otto.do("POST", "/api/v1/agents", `{"name":"second-bot","owner_id":"`+c.personID("oona")+`","ttl_hours":1}`)
	if made.status != 201 {
		t.Fatalf("create: %d %s", made.status, made.body)
	}
	second := header("Authorization", "Bearer "+made.json["token"].(string))
	if r := c.grant(otto, allowRead, "second-bot incident.get allow"); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	const share = dispatches / 2
	if err := c.tickets.SetFault(tickets.FaultTimeout, share); err != nil {
		t.Fatal(err)
	}
	answers := make(chan int, share+4)
	var wait sync.WaitGroup
	for range share + 4 {
		wait.Go(func() { answers <- c.call(getBody).status })
	}
	// The calls above the share are refused at once.
	for range 4 {
		select {
		case status := <-answers:
			if status != 503 {
				t.Errorf("above the share: %d", status)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("more calls than the share are waiting for the target")
		}
	}
	for deadline := time.Now().Add(3 * time.Second); c.tickets.Stats().Fault.Count > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the target did not get the held calls")
		}
	}
	if r := c.call(getBody, second); r.status != 200 {
		t.Errorf("another agent: %d %s", r.status, r.body)
	}
	wait.Wait()
	if r := c.call(getBody); r.status != 200 {
		t.Errorf("after the target answered: %d %s", r.status, r.body)
	}
}

// A provider that hangs affects sign-in and nothing else.
func TestHangingProvider(t *testing.T) {
	release := make(chan struct{})
	hanging := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(hanging.Close)
	c := newConnected(t, func(c *Config) { c.OIDC.Issuer = hanging.URL })
	reader := c.signIn()
	var wait sync.WaitGroup
	var refused atomic.Int32
	for range 2 * outerLimit {
		wait.Go(func() {
			if c.manage("GET", "/auth/login", "").status == 503 {
				refused.Add(1)
			}
		})
	}
	for deadline := time.Now().Add(3 * time.Second); refused.Load() != 2*outerLimit-signInLimit; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d sign-ins were refused at once", refused.Load())
		}
	}
	for range 20 {
		if r := reader.do("GET", "/api/v1/me", ""); r.status != 200 {
			t.Fatalf("a signed-in person: %d %s", r.status, r.body)
		}
		if live, ready := c.manage("GET", "/livez", ""), c.manage("GET", "/readyz", ""); live.status != 200 || ready.status != 200 {
			t.Fatalf("probes: %d %d", live.status, ready.status)
		}
	}
	close(release)
	wait.Wait()
}

// A provider that stalls while it exchanges the code affects sign-in only.
func TestHangingExchange(t *testing.T) {
	c := newConnected(t)
	reader := c.signIn()
	provider, release := c.login.Config.Handler, make(chan struct{})
	var waiting atomic.Int32
	c.login.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			waiting.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		provider.ServeHTTP(w, r)
	})
	var wait sync.WaitGroup
	type attempt struct {
		callback string
		cookie   *http.Cookie
	}
	var attempts []attempt
	for range 2 * outerLimit {
		location, cookie := c.begin()
		callback, err := c.issuer.SignIn(location, "lab-operator")
		if err != nil {
			t.Fatal(err)
		}
		attempts = append(attempts, attempt{callback, cookie})
	}
	for _, a := range attempts {
		wait.Go(func() { c.finish(a.callback, a.cookie) })
	}
	for deadline := time.Now().Add(3 * time.Second); waiting.Load() < signInLimit; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d exchanges are open", waiting.Load())
		}
	}
	for range 20 {
		if me, ready := reader.do("GET", "/api/v1/me", ""), c.manage("GET", "/readyz", ""); me.status != 200 || ready.status != 200 {
			t.Fatalf("me %d, ready %d", me.status, ready.status)
		}
	}
	close(release)
	wait.Wait()
}

// A removal that commits first wins, even over a request that is already open.
func TestRemovalDuringRequest(t *testing.T) {
	c := newReviewed(t)
	p := c.ask(closeBody)
	c.approve(p)
	if err := c.tickets.SetFault(tickets.FaultDropAfter, 1); err != nil {
		t.Fatal(err)
	}
	if r := c.resume(p, closeBody); r.json["state"] != "unknown" {
		t.Fatalf("resume: %d %s", r.status, r.body)
	}
	agent := "/api/v1/agents/" + c.agentID("triage-bot")
	otto := c.person("otto", "Otto Operator", "lab-operator", "active", `"operator"`)
	removed := c.person("otto", "Otto Operator", "lab-operator", "disabled", "")
	// The person stays an operator, but someone else signs in as them now.
	replaced := c.person("otto", "Otto Operator", "lab-stranger", "active", `"operator"`)
	open := c.ask(closing("INC-1043", 3))
	for name, x := range map[string]struct{ method, path, body, tag string }{
		"vote":         {"POST", "/api/v1/approvals/" + open.approval + "/vote", `{"vote":"approve","reason":"matches_ticket"}`, `"1"`},
		"create agent": {"POST", "/api/v1/agents", `{"name":"late-bot","owner_id":"` + c.personID("triage-owner") + `","ttl_hours":1}`, ""},
		"rotate":       {"POST", agent + "/rotate", `{}`, `"1"`},
		"disable":      {"PATCH", agent, `{"status":"disabled"}`, `"1"`},
		"publish":      {"POST", "/api/v1/policies", c.document(allowRead), `"p2"`},
		"reconcile":    {"POST", "/api/v1/calls/" + p.call + "/reconcile", `{"effect":"no_effect","receipt_ref":"rcpt-1"}`, ""},
	} {
		// Everything except the removal itself and the sessions.
		changes := func() int {
			return c.count(`SELECT count(*) FROM aegis.events WHERE kind NOT IN ('membership.changed', 'session.opened', 'session.closed')`)
		}
		for how, removal := range map[string]string{"removed": removed, "replaced": replaced} {
			subject := "lab-operator"
			if name == "vote" {
				subject = "lab-reviewer"
				removal = strings.NewReplacer("otto", "rita", "Otto Operator", "Rita Reviewer", "lab-operator", "lab-reviewer", `"operator"`, `"reviewer","analyst"`).Replace(removal)
			}
			c.apply(otto)
			c.apply(c.person("rita", "Rita Reviewer", "lab-reviewer", "active", `"reviewer","analyst"`))
			person := c.as(subject)
			before := changes()
			body, send := io.Pipe()
			reading := make(chan struct{})
			done := make(chan reply, 1)
			go func() {
				r := httptest.NewRequest(x.method, "http://"+managementHost+x.path, &notice{Reader: body, reached: reading})
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Origin", origin)
				r.Header.Set("X-CSRF-Token", person.csrf)
				if x.tag != "" {
					r.Header.Set("If-Match", x.tag)
				}
				r.AddCookie(person.cookie)
				rec := httptest.NewRecorder()
				c.app.management.ServeHTTP(rec, r)
				done <- read(rec)
			}()
			select {
			case <-reading:
			case r := <-done:
				t.Fatalf("%s ended early: %d %s", name, r.status, r.body)
			}
			c.apply(removal)
			_, _ = io.WriteString(send, x.body)
			_ = send.Close()
			if r := <-done; r.status != 403 {
				t.Errorf("%s by a %s person: %d %s", name, how, r.status, r.body)
			}
			if n := changes(); n != before {
				t.Errorf("%s by a %s person left %d events", name, how, n-before)
			}
		}
	}
}

// A flood of probes cannot make the service look down.
func TestProbeFlood(t *testing.T) {
	l := newLab(t)
	stop := make(chan struct{})
	var flood sync.WaitGroup
	for range 24 {
		flood.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					l.manage("GET", "/readyz", "")
				}
			}
		})
	}
	defer func() { close(stop); flood.Wait() }()
	for deadline := time.Now().Add(3 * time.Second); l.manage("GET", "/readyz", "").status != 200; {
		if time.Now().After(deadline) {
			t.Fatal("never ready")
		}
	}
	reader := l.signIn()
	for range 100 {
		live, ready, me := l.manage("GET", "/livez", ""), l.manage("GET", "/readyz", ""), reader.do("GET", "/api/v1/me", "")
		if live.status != 200 || ready.status != 200 || me.status != 200 {
			t.Fatalf("live %d, ready %d, me %d", live.status, ready.status, me.status)
		}
	}
	l.db.Interrupt(t)
	time.Sleep(readyFor + 200*time.Millisecond)
	for deadline := time.Now().Add(6 * time.Second); l.manage("GET", "/readyz", "").status != 503; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("an outage is not reported")
		}
	}
}

// notice reports the first read, which happens after the role check.
type notice struct {
	io.Reader
	reached chan struct{}
	once    sync.Once
}

func (n *notice) Read(b []byte) (int, error) {
	n.once.Do(func() { close(n.reached) })
	return n.Reader.Read(b)
}

// Background polls do not keep an unattended session alive.
func TestIdleSession(t *testing.T) {
	c := newConnected(t)
	idle := func() {
		c.exec(`UPDATE aegis.sessions SET last_seen_at = last_seen_at - interval '14 minutes'`)
	}
	active := c.as("lab-operator")
	background := header(http.CanonicalHeaderKey("Aegis-Background"), "1")
	for range 3 {
		idle()
		if r := active.do("GET", "/api/v1/events", ""); r.status != 200 {
			t.Fatalf("an active session ended: %d %s", r.status, r.body)
		}
	}
	unattended := c.as("lab-analyst")
	idle()
	if r := unattended.do("GET", "/api/v1/events", "", background); r.status != 200 {
		t.Fatalf("a poll within the limit: %d %s", r.status, r.body)
	}
	idle()
	want(t, unattended.do("GET", "/api/v1/events", "", background), 401, "unauthenticated")
}
