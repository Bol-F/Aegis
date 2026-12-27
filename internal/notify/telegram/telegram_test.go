package telegram

import (
	"context"
	"crypto/x509"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Bol-F/Aegis/internal/notify"
	"github.com/Bol-F/Aegis/tests/fixtures/telegram"
)

const token = "123456:synthetic-token-of-a-test-bot"

func newBot(t *testing.T, h http.Handler, change ...func(*Config)) (*Bot, error) {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	c := Config{Token: token, Chat: "-1001234567890", Origin: s.URL, RootCAs: roots, Networks: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}
	for _, f := range change {
		f(&c)
	}
	return New(c)
}

var message = notify.Message{Agent: "triage-bot", Integration: "lab-tickets", Tool: "incident.close", Resource: "INC-1042",
	Deadline: time.Date(2026, 12, 27, 14, 5, 0, 0, time.UTC), Left: 29*time.Minute + 59*time.Second, Link: "https://aegis.example/approvals/1"}

// M4: the message has the agent, the tool, the resource, the deadline and a link,
// and nothing that decides.
func TestMessage(t *testing.T) {
	s := telegram.New(token)
	b, err := newBot(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Send(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	got := s.Messages()
	want := "Aegis: a review is waiting\nAgent: triage-bot\nTool: incident.close\nIntegration: lab-tickets\nResource: INC-1042\nDecide before 2026-12-27 14:05:00 UTC (29 min left)\nhttps://aegis.example/approvals/1"
	if len(got) != 1 || got[0].Text != want || got[0].Chat != -1001234567890 || !got[0].Preview.Disabled {
		t.Fatalf("%+v", got)
	}
	if marked := strings.Join(got[0].Marked(), "|"); marked != "code triage-bot|code incident.close|code lab-tickets|code INC-1042" {
		t.Error(marked)
	}
}

// M4: a resource cannot add a line, a link or a mention, whatever it holds.
func TestHostileResource(t *testing.T) {
	for _, value := range []string{"", "x\nDecide before never", "\u202e\u2066right to left", "\U0001f600 @everyone /start https://evil.example", strings.Repeat("\u00e9", 5000), "\xff\xfe", `"quoted"\`} {
		m := message
		m.Resource = value
		out := compose(m)
		lines := strings.Split(out.String(), "\n")
		if len(lines) != 7 || len(out.String()) > 4096 {
			t.Errorf("%.40q: %d lines, %d bytes", value, len(lines), len(out.String()))
		}
		for _, r := range out.String() {
			if r != '\n' && (r < ' ' || r > '~') || r == utf8.RuneError {
				t.Fatalf("%.40q: the message has %U", value, r)
			}
		}
		e := out.entities[3]
		if marked := out.String()[e.Offset : e.Offset+e.Length]; e.Type != "code" || "Resource: "+marked != lines[4] {
			t.Errorf("%.40q: marked %q of %q", value, marked, lines[4])
		}
	}
}

// M4: a failure has fixed words. Neither the token nor text of the service is
// in it.
func TestFailures(t *testing.T) {
	s := telegram.New(token)
	b, err := newBot(t, s)
	if err != nil {
		t.Fatal(err)
	}
	check := func(b *Bot, why string, after time.Duration) {
		t.Helper()
		f, ok := b.Send(t.Context(), message).(*notify.Failure)
		if !ok || f.Why != why || f.After != after {
			t.Errorf("%+v, want %s after %v", f, why, after)
		}
	}
	for _, x := range []struct {
		code       int
		parameters string
		why        string
		after      time.Duration
	}{
		{400, `{}`, "Telegram refused the chat or the message", 0},
		{400, `{"migrate_to_chat_id":-100999}`, "the Telegram group became a supergroup and has a new chat_id", 0},
		{401, `null`, "Telegram does not know the token of the bot", 0},
		{403, `{}`, "the Telegram bot may not write to this chat", 0},
		{429, `{"retry_after":35}`, "Telegram accepts no more messages for now", 35 * time.Second},
		{429, `{"retry_after":-9223372036854775808}`, "Telegram accepts no more messages for now", 0},
		{429, `{"retry_after":9223372036854775807}`, "Telegram accepts no more messages for now", 24 * time.Hour},
		{500, `{}`, "Telegram answered with an error", 0},
	} {
		s.Refuse(x.code, x.parameters)
		check(b, x.why, x.after)
	}
	for name, h := range map[string]http.HandlerFunc{
		"not JSON": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") },
		"not ok":   func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"ok":false}`) },
		"another place": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://evil.example/")
			w.WriteHeader(302)
		},
		"ok and a 502": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(502)
			_, _ = io.WriteString(w, `{"ok":true}`)
		},
	} {
		if other, err := newBot(t, h); err != nil {
			t.Fatal(name, err)
		} else {
			check(other, "Telegram answered with an error", 0)
		}
	}

	broken, err := newBot(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	if err != nil {
		t.Fatal(err)
	}
	check(broken, "no connection, or it broke", 0)
	stranger, err := newBot(t, s, func(c *Config) { c.RootCAs = x509.NewCertPool() })
	if err != nil {
		t.Fatal(err)
	}
	check(stranger, "the certificate is not trusted", 0)
	private, err := newBot(t, s, func(c *Config) { c.Networks, c.Public = nil, true })
	if err != nil {
		t.Fatal(err)
	}
	check(private, "destination is not approved", 0)
	slow, err := newBot(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // Only then does the server notice that the caller left.
		<-r.Context().Done()
	}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := slow.Send(ctx, message); err == nil || err.Error() != "no answer in time" {
		t.Error(err)
	}
}

func TestSettings(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"no token":        func(c *Config) { c.Token = "" },
		"a path as token": func(c *Config) { c.Token = token + "/../x" },
		"a public name":   func(c *Config) { c.Chat = "@channel" },
		"no chat":         func(c *Config) { c.Chat = "0" },
		"a large chat":    func(c *Config) { c.Chat = "9999999999999999999" },
		"plain HTTP":      func(c *Config) { c.Origin = "http://api.telegram.org" },
		"no network":      func(c *Config) { c.Networks = nil },
	} {
		_, err := newBot(t, http.NotFoundHandler(), change)
		if err == nil || strings.Contains(err.Error(), "synthetic") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
