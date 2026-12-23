package main

import (
	"bytes"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"
)

// cutter forwards PostgreSQL traffic and can interfere with one COMMIT.
type cutter struct {
	port int
	next atomic.Pointer[func(*severed)]
	// away makes the database unreachable through this cutter.
	away atomic.Bool
}

// severed is a connection whose COMMIT was held back. The client hears nothing
// more from the server.
type severed struct {
	client, server net.Conn
	commit         []byte
	answered       chan struct{}
}

// deliver sends the COMMIT and waits until the server has answered it.
func (s *severed) deliver() {
	_, _ = s.server.Write(s.commit)
	select {
	case <-s.answered:
	case <-time.After(5 * time.Second):
	}
}

// fatal tells the client that the server ended the session, in place of the
// answer to the COMMIT.
func (s *severed) fatal() {
	body := []byte("SFATAL\x00VFATAL\x00C57P01\x00Mterminating connection due to administrator command\x00\x00")
	head := []byte{'E', 0, 0, 0, byte(len(body) + 4)}
	_, _ = s.client.Write(append(head, body...))
}

func (s *severed) hangUp() { _ = s.client.Close() }

// lost lets the COMMIT happen and loses its confirmation.
func lost(s *severed) { s.deliver() }

// cut interferes with the next COMMIT and closes done afterwards.
func (c *cutter) cut(how func(*severed)) (done chan struct{}) {
	done = make(chan struct{})
	f := func(s *severed) { how(s); close(done) }
	c.next.Store(&f)
	return done
}

func newCutter(t *testing.T, target int) *cutter {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	c := &cutter{port: l.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			if c.away.Load() {
				_ = client.Close()
				continue
			}
			server, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(target)))
			if err != nil {
				_ = client.Close()
				continue
			}
			var muted atomic.Bool
			answered := make(chan struct{}, 1)
			go func() {
				defer func() { _ = server.Close(); _ = client.Close() }()
				buf := make([]byte, 32<<10)
				for {
					n, err := client.Read(buf)
					if c.away.Load() {
						return
					}
					if n > 0 && bytes.Contains(buf[:n], []byte("commit\x00")) {
						if how := c.next.Swap(nil); how != nil {
							muted.Store(true)
							(*how)(&severed{client, server, bytes.Clone(buf[:n]), answered})
							return
						}
					}
					_, _ = server.Write(buf[:n])
					if err != nil {
						return
					}
				}
			}()
			go func() {
				buf := make([]byte, 32<<10)
				for {
					n, err := server.Read(buf)
					if muted.Load() {
						select {
						case answered <- struct{}{}:
						default:
						}
					} else {
						_, _ = client.Write(buf[:n])
					}
					if err != nil {
						_ = client.Close()
						return
					}
				}
			}()
		}
	}()
	return c
}

// behind puts a cutter between the processes of a lab and the database.
func behind(t *testing.T, cut **cutter) func(*Config) {
	return func(c *Config) {
		*cut = newCutter(t, c.Database.Port)
		c.Database.Port = (*cut).port
	}
}

func finished(t *testing.T, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("no commit was interrupted")
	}
}

// withCutter is a reviewed lab behind a cutter.
func withCutter(t *testing.T) (*reviewed, *cutter) {
	t.Helper()
	var cut *cutter
	c := newReviewed(t, behind(t, &cut))
	return c, cut
}

// P1-OUT-01. A commit whose confirmation is lost is never reported as a
// decision, and nothing is sent. Repeating the request then shows what was
// stored, once.
func TestInterruptedCommit(t *testing.T) {
	// interrupt loses the confirmation of a request and checks that the target
	// received nothing for it.
	interrupt := func(c *reviewed, cut *cutter, ask func() reply) {
		c.t.Helper()
		before := c.tickets.Stats().Requests
		done := cut.cut(lost)
		want(c.t, ask(), 503, "storage_unavailable")
		finished(c.t, done)
		if n := c.tickets.Stats().Requests - before; n != 0 {
			c.t.Fatalf("the target received %d requests", n)
		}
	}
	t.Run("denial", func(t *testing.T) {
		var cut *cutter
		l := newLab(t, behind(t, &cut))
		key := header("Idempotency-Key", uuid.New().String())
		done := cut.cut(lost)
		want(t, l.call(closeBody, key), 503, "storage_unavailable")
		finished(t, done)
		want(t, l.call(closeBody, key), 403, "close_forbidden")
		if l.calls() != 1 || l.kinds("call.denied") != 1 {
			t.Fatal("the interrupted commit was duplicated or lost")
		}
	})
	t.Run("allowed read", func(t *testing.T) {
		c, cut := withCutter(t)
		key := header("Idempotency-Key", uuid.New().String())
		interrupt(c, cut, func() reply { return c.call(getBody, key) })
		want(t, c.call(getBody, key), 502, "dispatch_expired")
		if n := c.tickets.Stats().Requests; n != 0 || c.kinds("call.permitted") != 1 || c.kinds("call.failed") != 1 {
			t.Errorf("the target received %d requests", n)
		}
		want(t, c.call(getBody), 200, "completed")
	})
	t.Run("review request", func(t *testing.T) {
		c, cut := withCutter(t)
		p := pending{key: header("Idempotency-Key", uuid.New().String())}
		interrupt(c, cut, func() reply { return c.call(closeBody, p.key) })
		r := c.call(closeBody, p.key)
		if r.status != 202 || r.json["state"] != "pending" || r.json["replayed"] != true || c.kinds("approval.requested") != 1 {
			t.Fatalf("repeated: %d %s", r.status, r.body)
		}
		p.call, p.approval = r.json["call_id"].(string), r.json["approval_id"].(string)
		c.approve(p)
		want(t, c.resume(p, closeBody), 200, "completed")
	})
	t.Run("vote", func(t *testing.T) {
		c, cut := withCutter(t)
		p := c.ask(closeBody)
		vote := func() reply { return c.rita.vote(p.approval, "1", "approve", "matches_ticket") }
		interrupt(c, cut, vote)
		want(t, vote(), 409, "already_decided")
		if n := c.kinds("approval.granted"); n != 1 || c.tickets.Stats().Requests != 0 {
			t.Errorf("%d votes", n)
		}
		want(t, c.resume(p, closeBody), 200, "completed")
	})
	t.Run("publication", func(t *testing.T) {
		c, cut := withCutter(t)
		published := c.kinds("policy.published")
		tag := c.otto.do("GET", "/api/v1/policies/active", "").json["etag"].(string)
		publish := func() reply {
			return c.otto.do("POST", "/api/v1/policies", c.document(denyClose), header("If-Match", `"`+tag+`"`))
		}
		interrupt(c, cut, publish)
		want(t, publish(), 412, "stale")
		if n := c.kinds("policy.published") - published; n != 1 {
			t.Errorf("%d publications", n)
		}
		want(t, c.call(getBody), 403, "no_grant")
		if n := c.tickets.Stats().Requests; n != 0 {
			t.Errorf("the target received %d requests", n)
		}
	})
}

// A reservation whose confirmation is lost was never sent. Aegis ends exactly
// that one, so the resource is free and nobody has to reconcile it.
func TestLostReservation(t *testing.T) {
	granted := func(t *testing.T) (*reviewed, *cutter, pending) {
		c, cut := withCutter(t)
		p := c.ask(closeBody)
		c.approve(p)
		return c, cut, p
	}
	// ended checks the final record, and that the target never saw the call.
	ended := func(c *reviewed, p pending) {
		c.t.Helper()
		if s := c.status(p.call); s.status != 200 || s.json["state"] != "failed" || s.json["reason"] != "dispatch_expired" {
			c.t.Errorf("status %d %s", s.status, s.body)
		}
		want(c.t, c.resume(p, closeBody), 502, "dispatch_expired")
		if got := c.history(p.call); got != "approval.requested approval.granted approval.consumed call.permitted call.failed" {
			c.t.Errorf("history %s", got)
		}
		if n := c.tickets.Stats().Requests; n != 0 {
			c.t.Errorf("the target received %d requests", n)
		}
		c.ask(closeBody)
		c.checkLedger()
	}
	for name, how := range map[string]func(*severed){
		"lost": lost,
		// The COMMIT reaches the server while the withdrawal already waits.
		"late":  func(s *severed) { s.hangUp(); time.Sleep(300 * time.Millisecond); s.deliver() },
		"fatal": func(s *severed) { s.deliver(); s.fatal() },
	} {
		t.Run(name, func(t *testing.T) {
			c, cut, p := granted(t)
			done := cut.cut(how)
			want(t, c.resume(p, closeBody), 503, "storage_unavailable")
			finished(t, done)
			ended(c, p)
		})
	}
	// An equal request may reserve the call again and send it. The withdrawal
	// must not touch that reservation.
	t.Run("equal resume", func(t *testing.T) {
		c, cut, p := granted(t)
		var second reply
		var group sync.WaitGroup
		done := cut.cut(func(*severed) {
			group.Go(func() { second = c.resume(p, closeBody) })
			c.waiting(1)
		})
		want(t, c.resume(p, closeBody), 503, "storage_unavailable")
		finished(t, done)
		group.Wait()
		want(t, second, 200, "completed")
		if s := c.status(p.call); s.json["state"] != "succeeded" || c.tickets.Stats().Closes != 1 {
			t.Errorf("status %s, %d closes", s.body, c.tickets.Stats().Closes)
		}
		c.checkLedger()
	})
	t.Run("database away", func(t *testing.T) {
		c, cut, p := granted(t)
		done := cut.cut(func(s *severed) { s.deliver(); cut.away.Store(true) })
		want(t, c.resume(p, closeBody), 503, "storage_unavailable")
		finished(t, done)
		if err := c.app.core.Sweep(t.Context(), time.Hour); err == nil {
			t.Error("a recovery pass without a database reported success")
		}
		cut.away.Store(false)
		if n := c.count(`SELECT count(*) FROM aegis.calls WHERE state = 'dispatching'`); n != 1 {
			t.Fatalf("%d open reservations", n)
		}
		if err := c.app.core.Sweep(t.Context(), time.Hour); err != nil {
			t.Fatal(err)
		}
		ended(c, p)
	})
	// One reservation that cannot be ended must not hold up the others.
	t.Run("blocked", func(t *testing.T) {
		c, cut, p := granted(t)
		other := c.ask(closing("INC-1043", 3))
		c.approve(other)
		c.exec(`ALTER TABLE aegis.events ADD CONSTRAINT broken CHECK (kind <> 'call.succeeded') NOT VALID`)
		want(t, c.resume(other, closing("INC-1043", 3)), 504, "outcome_unknown")
		sent := c.tickets.Stats().Requests
		var release func()
		done := cut.cut(func(s *severed) {
			s.deliver()
			release = c.hold(`SELECT 1 FROM aegis.calls WHERE id = '` + p.call + `' FOR UPDATE`)
		})
		want(t, c.resume(p, closeBody), 503, "storage_unavailable")
		finished(t, done)
		if err := c.app.core.Sweep(t.Context(), 0); err == nil {
			t.Error("the blocked reservation was not reported")
		}
		if s := c.status(other.call); s.json["state"] != "unknown" {
			t.Errorf("the other call: %s", s.body)
		}
		release()
		if err := c.app.core.Sweep(t.Context(), time.Hour); err != nil {
			t.Fatal(err)
		}
		if s := c.status(p.call); s.json["reason"] != "dispatch_expired" || c.tickets.Stats().Requests != sent {
			t.Errorf("status %s", s.body)
		}
	})
}
