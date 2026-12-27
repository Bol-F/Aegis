package main

import (
	json "encoding/json/v2"
	"encoding/pem"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/tests/fixtures/telegram"
)

const botToken = "123456:synthetic-token-of-a-test-bot"

// withChat starts a synthetic Bot API and names it in the configuration.
func withChat(t *testing.T, to **telegram.Service) func(*Config) {
	*to = telegram.New(botToken)
	s := httptest.NewUnstartedServer(*to)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	return func(c *Config) {
		write(t, filepath.Join(c.SecretsDir, "telegram_token"), botToken)
		root := filepath.Join(t.TempDir(), "telegram.pem")
		write(t, root, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))
		c.Notifications = &NotificationsConfig{ConsoleURL: origin, Telegram: &TelegramConfig{ChatID: "-1001234567890", TokenFile: "telegram_token",
			Origin: s.URL, RootCA: root, Networks: []string{"127.0.0.0/8"}}}
	}
}

// due makes every waiting notice due, as if its pause had passed.
func (l *lab) due() {
	l.t.Helper()
	l.rewrite(`UPDATE aegis.notifications SET next_attempt_at = clock_timestamp() - interval '1 second' WHERE state = $1`, "waiting")
}

func (l *lab) notices(state string) int {
	l.t.Helper()
	return l.count(`SELECT count(*) FROM aegis.notifications WHERE state = $1`, state)
}

// M4, acceptance: a review is noticed, decided and used without anyone watching
// the console.
func TestReviewIsAnnounced(t *testing.T) {
	var chat *telegram.Service
	c := newReviewed(t, lasting, withChat(t, &chat))
	c.app.sender.Step(t.Context())
	if n := chat.Tries(); n != 0 {
		t.Fatalf("%d messages without a review", n)
	}
	want(t, c.call(getBody), 200, "completed")
	p := c.ask(closeBody)
	want(t, c.call(closeBody, p.key), 202, "approval_required") // A repeated request is no second review.
	c.app.sender.Step(t.Context())
	c.app.sender.Step(t.Context())
	got := chat.Messages()
	if len(got) != 1 || c.notices("sent") != 1 || c.notices("waiting") != 0 {
		t.Fatalf("%d messages, %d sent", len(got), c.notices("sent"))
	}
	for _, part := range []string{"Agent: triage-bot\n", "Tool: incident.close\n", "Integration: lab-tickets\n", "Resource: INC-1042\n", " UTC (59 min left)\n"} {
		if !strings.Contains(got[0].Text, part) {
			t.Errorf("the message lacks %q: %s", part, got[0].Text)
		}
	}
	// The person opens the link, signs in and decides there.
	at := strings.LastIndex(got[0].Text, origin+"/approvals/")
	if at < 0 {
		t.Fatalf("no link: %s", got[0].Text)
	}
	page := strings.TrimPrefix(got[0].Text[at:], origin)
	want(t, c.manage("GET", "/api/v1"+page, ""), 401, "unauthenticated")
	if r := c.rita.do("POST", "/api/v1"+page+"/vote", `{"vote":"approve","reason":"matches_ticket"}`, header("If-Match", `"1"`)); r.status != 200 {
		t.Fatalf("vote: %d %s", r.status, r.body)
	}
	want(t, c.resume(p, closeBody), 200, "completed")
	c.checkLedger()
}

// M4: whatever happens to the message, the review stays as it is.
func TestFailedNoticeChangesNothing(t *testing.T) {
	var chat *telegram.Service
	c := newReviewed(t, lasting, withChat(t, &chat))
	events := func() int { return c.count(`SELECT count(*) FROM aegis.events`) }
	p := c.ask(closeBody)
	before := events()
	for _, code := range []int{500, 401, 403, 400, 429} {
		chat.Refuse(code, `{"retry_after":7}`)
		c.app.sender.Step(t.Context())
		c.due()
	}
	if chat.Tries() != 5 || events() != before || c.notices("waiting") != 1 {
		t.Fatalf("%d tries, %d new events", chat.Tries(), events()-before)
	}
	if r := c.status(p.call); r.json["state"] != "pending" {
		t.Errorf("the call: %s", r.body)
	}
	c.approve(p)
	want(t, c.resume(p, closeBody), 200, "completed")
	c.app.sender.Step(t.Context())
	if chat.Tries() != 5 || c.notices("dropped") != 1 {
		t.Errorf("a decided review was announced")
	}

	q := c.ask(closing("INC-1043", 3))
	c.app.sender.Step(t.Context())
	c.passed(q, 60)
	c.app.sender.Step(t.Context())
	chat.Fail(nil)
	u := c.ask(closing("INC-1043", 3))
	c.app.sender.Step(t.Context())
	if got := chat.Messages(); len(got) != 1 || !strings.Contains(got[0].Text, u.approval) {
		t.Errorf("%+v", got)
	}
	logs := c.logs.String()
	for text, n := range map[string]int{"a notification did not arrive": 1, "a review ran out and nobody was told": 1, "notifications arrive again": 1, q.approval: 1, "synthetic-token": 0, "text of the service": 0} {
		if got := strings.Count(logs, text); got != n {
			t.Errorf("%q is %d times in the log, want %d", text, got, n)
		}
	}
	// A person decided this one in the console before the message could be sent.
	v := c.ask(closing("INC-1044", 12))
	c.approve(v)
	c.passed(v, 60)
	if err := c.app.core.SweepReviews(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.app.sender.Step(t.Context())
	if strings.Contains(c.logs.String(), v.approval) {
		t.Error("a review that somebody decided counts as one that nobody was told about")
	}
	counters := c.otto.do("GET", "/api/v1/health", "").json["counters"].(map[string]any)
	if counters["notification_failed"] != 6.0 || counters["notification_missed"] != 1.0 {
		t.Errorf("%v", counters)
	}
	c.checkLedger()
}

// M4: a review and its notice are written together or not at all.
func TestNoticeSharesTheTransaction(t *testing.T) {
	var chat *telegram.Service
	c := newReviewed(t, withChat(t, &chat))
	c.exec(`ALTER TABLE aegis.notifications ADD CONSTRAINT broken CHECK (attempts > 0) NOT VALID`)
	want(t, c.call(closeBody), 503, "storage_unavailable")
	if n := c.count(`SELECT count(*) FROM aegis.approvals`); n != 0 {
		t.Errorf("%d reviews without a notice", n)
	}
	c.exec(`ALTER TABLE aegis.notifications DROP CONSTRAINT broken`)
	c.ask(closeBody)
	if c.notices("waiting") != 1 {
		t.Error("no notice")
	}

	// Without a channel nothing piles up.
	c.app.close()
	c.config.Notifications = nil
	c.start()
	if c.app.sender != nil {
		t.Error("a sender without a channel")
	}
	c.ask(closing("INC-1043", 3))
	if c.notices("waiting") != 1 {
		t.Error("a notice that nobody sends")
	}
}

// M4: a crash and a lost record of a delivery neither lose a message nor repeat
// it more than needed.
func TestNoticeAfterCrash(t *testing.T) {
	var chat *telegram.Service
	c := newReviewed(t, lasting, withChat(t, &chat))
	db, err := c.config.open(t.Context(), roleEnforce, fileEnforcePassword, 4, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	outbox := postgres.EnforceStore{DB: db}

	// The process took the notice and died before it sent anything.
	c.ask(closeBody)
	if n, err := outbox.NextNotice(t.Context(), 30*time.Second); err != nil || n.Attempts != 1 {
		t.Fatalf("%+v %v", n, err)
	}
	c.start()
	c.app.sender.Step(t.Context())
	if chat.Tries() != 0 {
		t.Fatal("a second sender took the same notice")
	}
	c.due() // The lease ends.
	c.app.sender.Step(t.Context())
	if len(chat.Messages()) != 1 {
		t.Fatal("the message is lost")
	}

	// The message arrived, but the outbox could not be told.
	c.ask(closing("INC-1043", 3))
	c.exec(`ALTER TABLE aegis.notifications ADD CONSTRAINT broken CHECK (state <> 'sent') NOT VALID`)
	for range 3 {
		c.app.sender.Step(t.Context())
		c.due()
	}
	if len(chat.Messages()) != 2 || c.notices("waiting") != 1 {
		t.Fatalf("%d messages", len(chat.Messages()))
	}
	c.exec(`ALTER TABLE aegis.notifications DROP CONSTRAINT broken`)
	c.app.sender.Step(t.Context())
	if len(chat.Messages()) != 2 || c.notices("sent") != 2 {
		t.Errorf("%d messages, %d sent", len(chat.Messages()), c.notices("sent"))
	}

	// The answer of Telegram is lost. Nobody can tell whether the message arrived,
	// so it is sent again.
	c.ask(closing("INC-1044", 1))
	chat.Fail(func(w http.ResponseWriter) bool { w.WriteHeader(502); return true })
	c.app.sender.Step(t.Context())
	chat.Fail(nil)
	c.due()
	c.app.sender.Step(t.Context())
	if len(chat.Messages()) != 4 {
		t.Errorf("%d messages", len(chat.Messages()))
	}
}

// M4: several senders share the outbox, and the soonest deadline comes first.
func TestSendersShareTheOutbox(t *testing.T) {
	var chat *telegram.Service
	c := newReviewed(t, lasting, withChat(t, &chat))
	p := c.ask(closeBody)
	c.rewrite(`INSERT INTO aegis.calls SELECT r.* FROM aegis.calls c CROSS JOIN generate_series(1, 40) n CROSS JOIN LATERAL jsonb_populate_record(c, jsonb_build_object(
		'id', md5('call' || n)::uuid, 'resource', 'INC-' || n, 'retry_digest', '\x' || encode(sha256(n::text::bytea), 'hex'))) r WHERE c.id::text = $1`, p.call)
	c.rewrite(`INSERT INTO aegis.approvals SELECT r.* FROM aegis.approvals a CROSS JOIN generate_series(1, 40) n CROSS JOIN LATERAL jsonb_populate_record(a, jsonb_build_object(
		'id', md5('review' || n)::uuid, 'call_id', md5('call' || n)::uuid, 'expires_at', a.expires_at - n * interval '1 second')) r WHERE a.id::text = $1`, p.approval)
	c.rewrite(`INSERT INTO aegis.notifications (tenant_id, approval_id) SELECT tenant_id, id FROM aegis.approvals WHERE id::text <> $1`, p.approval)
	db, err := c.config.open(t.Context(), roleEnforce, fileEnforcePassword, 4, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	outbox := postgres.EnforceStore{DB: db}
	first, err := outbox.NextNotice(t.Context(), time.Minute)
	if err != nil || first.Resource != "INC-40" {
		t.Fatalf("%+v %v", first, err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	taken := map[string]int{first.Resource: 1}
	for range 4 {
		wg.Go(func() {
			for {
				n, err := outbox.NextNotice(t.Context(), time.Minute)
				if err == ports.ErrNotFound {
					// The rows that others hold are skipped, so look once more.
					time.Sleep(20 * time.Millisecond)
					if n, err = outbox.NextNotice(t.Context(), time.Minute); err == ports.ErrNotFound {
						return
					}
				}
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				taken[n.Resource]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(taken) != 41 {
		t.Errorf("%d notices were taken", len(taken))
	}
	for name, n := range taken {
		if n != 1 {
			t.Errorf("%s was taken %d times", name, n)
		}
	}
}

// M4: another tenant's notices stay out of reach.
func TestNoticesKeepTenantsApart(t *testing.T) {
	var chat *telegram.Service
	c := newReviewed(t, withChat(t, &chat))
	c.ask(closeBody)
	other := c.neighbour()
	other.config.Targets = nil
	write(t, filepath.Join(other.config.SecretsDir, "telegram_token"), botToken)
	other.config.OIDC = nil
	other.start()
	other.app.sender.Step(t.Context())
	if chat.Tries() != 0 {
		t.Error("the other tenant sent the notice")
	}
}

// M4: an operator can try the channel, and a wrong configuration is refused.
func TestNotifyCommand(t *testing.T) {
	var chat *telegram.Service
	l := newLab(t, withChat(t, &chat))
	bot, err := l.config.bot()
	if err != nil {
		t.Fatal(err)
	}
	if err := bot.Test(t.Context()); err != nil || len(chat.Messages()) != 1 {
		t.Fatalf("%v, %d messages", err, len(chat.Messages()))
	}
	path := filepath.Join(t.TempDir(), "aegis.json")
	write(t, path, string(must(json.Marshal(l.config, json.OmitZeroStructFields(true)))))
	if err := runNotify(t.Context(), []string{"--config", path}); err != nil || len(chat.Messages()) != 2 {
		t.Errorf("the command: %v, %d messages", err, len(chat.Messages()))
	}
	// The guide shows settings that work beside the example of a pilot.
	_, block, _ := strings.Cut(content(t, runbook), "```json notifications\n")
	block, _, _ = strings.Cut(block, "\n}\n```")
	pilot := strings.Replace(content(t, "../../deploy/config/pilot.json"), uuid.Nil().String(), uuid.New().String(), 1)
	write(t, path, strings.TrimSuffix(strings.TrimSpace(pilot), "}")+","+strings.TrimPrefix(block, "{")+"}")
	if c, err := loadConfig(path); err != nil || c.Notifications == nil || c.Notifications.Telegram.ChatID == "" || c.Reviews.Minutes != 30 {
		t.Errorf("the settings of the guide: %v", err)
	}
	for name, change := range map[string]func(*NotificationsConfig){
		"another console":        func(n *NotificationsConfig) { n.ConsoleURL = "https://evil.example" },
		"a console with a path":  func(n *NotificationsConfig) { n.ConsoleURL = origin + "/" },
		"no channel":             func(n *NotificationsConfig) { n.Telegram = nil },
		"a token elsewhere":      func(n *NotificationsConfig) { n.Telegram.TokenFile = "../telegram_token" },
		"no token":               func(n *NotificationsConfig) { n.Telegram.TokenFile = "" },
		"networks of the public": func(n *NotificationsConfig) { n.Telegram.Origin = "" },
		"every address":          func(n *NotificationsConfig) { n.Telegram.Networks = []string{"0.0.0.0/0"} },
	} {
		c, copied := l.config, *l.config.Notifications.Telegram
		c.Notifications = &NotificationsConfig{ConsoleURL: origin, Telegram: &copied}
		change(c.Notifications)
		if err := c.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	public := l.config
	public.Notifications = &NotificationsConfig{ConsoleURL: origin, Telegram: &TelegramConfig{ChatID: "7", TokenFile: "telegram_token"}}
	if err := public.validate(); err != nil {
		t.Error(err)
	}
	if _, err := public.bot(); err != nil {
		t.Error(err)
	}
}
