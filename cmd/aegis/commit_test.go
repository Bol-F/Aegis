package main

import (
	"bytes"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"uuid"
)

// cutter forwards PostgreSQL traffic and can drop the connection right after
// a COMMIT reached the server, before its confirmation comes back.
type cutter struct {
	port int
	arm  atomic.Bool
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
			server, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(target)))
			if err != nil {
				_ = client.Close()
				continue
			}
			var muted atomic.Bool
			go func() {
				buf := make([]byte, 32<<10)
				for {
					n, err := client.Read(buf)
					if n > 0 {
						if bytes.Contains(buf[:n], []byte("commit\x00")) && c.arm.CompareAndSwap(true, false) {
							muted.Store(true)
						}
						_, _ = server.Write(buf[:n])
					}
					if err != nil {
						_ = server.Close()
						return
					}
				}
			}()
			go func() {
				buf := make([]byte, 32<<10)
				for {
					n, err := server.Read(buf)
					if muted.Load() || err != nil {
						// The server has answered, so the commit happened.
						_ = client.Close()
						_, _ = io.Copy(io.Discard, server)
						return
					}
					_, _ = client.Write(buf[:n])
				}
			}()
		}
	}()
	return c
}

// P1-OUT-01. A commit whose confirmation is lost is never reported as a
// decision. The same key then returns the one stored result.
func TestInterruptedCommit(t *testing.T) {
	var cut *cutter
	l := newLab(t, func(c *Config) {
		cut = newCutter(t, c.Database.Port)
		c.Database.Port = cut.port
	})
	key := header("Idempotency-Key", uuid.New().String())
	cut.arm.Store(true)
	want(t, l.call(closeBody, key), 503, "storage_unavailable")
	if cut.arm.Load() {
		t.Fatal("no commit was interrupted")
	}
	r := l.call(closeBody, key)
	want(t, r, 403, "close_forbidden")
	if l.calls() != 1 || l.kinds("call.denied") != 1 {
		t.Fatal("the interrupted commit was duplicated or lost")
	}
}
