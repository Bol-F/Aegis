package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"
)

// lasting gives reviews 60 minutes and their approvals 20.
func lasting(c *Config) { c.Reviews = ReviewsConfig{Minutes: 60, UseMinutes: 20} }

// passed lets time go by for a review and for the people behind it.
func (l *lab) passed(p pending, minutes int) {
	l.t.Helper()
	l.rewrite(`UPDATE aegis.agents SET standing_since = standing_since - $1 * interval '1 minute'`, minutes)
	l.rewrite(`UPDATE aegis.people SET standing_since = standing_since - $1 * interval '1 minute'`, minutes)
	l.rewrite(`UPDATE aegis.memberships SET updated_at = updated_at - $1 * interval '1 minute'`, minutes)
	l.rewrite(`UPDATE aegis.approvals SET created_at = created_at - $2 * interval '1 minute', expires_at = expires_at - $2 * interval '1 minute', voted_at = voted_at - $2 * interval '1 minute' WHERE id = $1`, p.approval, minutes)
}

// left checks how many minutes a review or its approval still has.
func (l *lab) left(p pending, minutes int) {
	l.t.Helper()
	var left float64
	if err := l.db.Admin(l.t).QueryRow(l.t.Context(), `SELECT extract(epoch FROM expires_at - clock_timestamp())::float8 / 60 FROM aegis.approvals WHERE id = $1`, p.approval).Scan(&left); err != nil {
		l.t.Fatal(err)
	}
	if left > float64(minutes) || left < float64(minutes)-1 {
		l.t.Errorf("%.2f minutes are left, want %d", left, minutes)
	}
}

// People have one time to decide, and the agent has its own time to use the
// approval, which starts with the vote.
func TestReviewTimes(t *testing.T) {
	c := newReviewed(t, lasting)
	p := c.ask(closeBody)
	c.left(p, 60)
	c.passed(p, 59)
	c.approve(p)
	c.left(p, 20)
	r := c.status(p.call)
	expires, err := time.Parse(time.RFC3339Nano, r.json["expires_at"].(string))
	if err != nil || time.Until(expires) < 19*time.Minute {
		t.Errorf("the agent is told %v %v", r.json["expires_at"], err)
	}
	c.passed(p, 19)
	if err := c.app.core.SweepReviews(t.Context()); err != nil {
		t.Fatal(err)
	}
	want(t, c.resume(p, closeBody), 200, "completed")

	// A review that nobody decides, and an approval that nobody uses.
	q := c.ask(closing("INC-1043", 3))
	c.passed(q, 60)
	if r := c.rita.vote(q.approval, "1", "approve", "matches_ticket"); r.status != http.StatusGone {
		t.Errorf("a late vote: %d %s", r.status, r.body)
	}
	c.reviewEnds(q, "expired", "expired", "approval_expired")
	u := c.ask(closing("INC-1043", 3))
	c.approve(u)
	c.passed(u, 20)
	want(t, c.resume(u, closing("INC-1043", 3)), 410, "approval_expired")
	c.reviewEnds(u, "expired", "expired", "approval_expired")
	c.checkLedger()
}

// The times are bounded in the configuration and in the database. Nobody
// but the database sets the deadline of an approval.
func TestReviewTimesAreBounded(t *testing.T) {
	for _, x := range []struct {
		minutes, use int
		valid        bool
	}{{1, 1, true}, {480, 60, true}, {481, 5, false}, {5, 61, false}, {-1, 5, false}, {5, -1, false}, {1 << 40, 5, false}} {
		c := Config{Reviews: ReviewsConfig{Minutes: x.minutes, UseMinutes: x.use}}
		if x.minutes == 1<<40 {
			c.Reviews.Minutes = int(uint(1) << 63 / uint(time.Minute)) // It would wrap to a small time.
		}
		c.defaults()
		if err := c.Reviews.check(); (err == nil) != x.valid {
			t.Errorf("%d and %d: %v", x.minutes, x.use, err)
		}
	}

	c := newReviewed(t, lasting)
	p := c.ask(closeBody)
	const again = `INSERT INTO aegis.approvals SELECT (jsonb_populate_record(a, jsonb_build_object('id', gen_random_uuid(), 'call_id', gen_random_uuid(), 'created_at', clock_timestamp(), 'expires_at', clock_timestamp() + `
	for name, sql := range map[string]string{
		"a longer review":     again + `interval '8 hours 1 minute'))).* FROM aegis.approvals a`,
		"a longer use":        again + `interval '1 hour', 'use_for', '61 minutes'))).* FROM aegis.approvals a`,
		"a review in advance": again + `interval '16 hours', 'created_at', clock_timestamp() + interval '9 hours'))).* FROM aegis.approvals a`,
		"without a use":       again + `interval '6 minutes', 'use_for', NULL))).* FROM aegis.approvals a`,
		"extended by a vote":  `UPDATE aegis.approvals SET state = 'approved', version = 2, reviewer_id = (SELECT id FROM aegis.people WHERE slug = 'rita'), vote_reason = 'matches_ticket', voted_at = now(), expires_at = now() + interval '3 hours'`,
		"a longer use later":  `UPDATE aegis.approvals SET state = 'approved', version = 2, reviewer_id = (SELECT id FROM aegis.people WHERE slug = 'rita'), vote_reason = 'matches_ticket', voted_at = now(), use_for = '1 hour'`,
	} {
		_, err := c.db.Admin(t).Exec(t.Context(), sql)
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		if s := err.Error(); !strings.Contains(s, "AE004") && !strings.Contains(s, "approvals_deadline") && !strings.Contains(s, "approvals_use") {
			t.Errorf("%s: %v", name, err)
		}
	}
	c.left(p, 60)
}

// Many long reviews do not hide one that lost its basis from the sweep.
func TestSweepSeesEveryReview(t *testing.T) {
	c := newReviewed(t, lasting)
	p := c.ask(closeBody)
	// 150 reviews of other agents that end earlier.
	c.rewrite(`INSERT INTO aegis.agents SELECT r.* FROM aegis.agents a CROSS JOIN generate_series(1, 150) n CROSS JOIN LATERAL jsonb_populate_record(a, jsonb_build_object(
		'id', md5('agent' || n)::uuid, 'slug', 'bot-' || n)) r WHERE a.id::text = $1`, c.agentID("triage-bot"))
	c.rewrite(`INSERT INTO aegis.calls SELECT r.* FROM aegis.calls c CROSS JOIN generate_series(1, 150) n CROSS JOIN LATERAL jsonb_populate_record(c, jsonb_build_object(
		'id', md5('call' || n)::uuid, 'agent_id', md5('agent' || n)::uuid, 'resource', 'INC-' || n, 'retry_digest', '\x' || encode(sha256(n::text::bytea), 'hex'))) r WHERE c.id::text = $1`, p.call)
	c.rewrite(`INSERT INTO aegis.approvals SELECT r.* FROM aegis.approvals a CROSS JOIN generate_series(1, 150) n CROSS JOIN LATERAL jsonb_populate_record(a, jsonb_build_object(
		'id', md5('review' || n)::uuid, 'call_id', md5('call' || n)::uuid, 'expires_at', a.expires_at - interval '1 minute')) r WHERE a.id::text = $1`, p.approval)
	c.exec(`UPDATE aegis.agents SET status = 'disabled', epoch = epoch + 1 WHERE slug = 'triage-bot'`)
	if err := c.app.core.SweepReviews(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := c.count(`SELECT count(*) FROM aegis.approvals WHERE id::text = $1 AND state = 'invalidated'`, p.approval); n != 1 {
		t.Error("the review of the disabled agent is still open")
	}
}

// The release before M4 preserves the longer times, although it knows
// only five minutes. Neither version may dispatch with the other seal.
func TestRollbackBeforeReviewTimes(t *testing.T) {
	binary := buildPrevious(t, beforeDailyUse)
	var old *previous
	c := newReviewed(t, lasting, func(config *Config) { old = newPrevious(t, binary, *config) })
	p, q := c.ask(closeBody), c.ask(closing("INC-1043", 3))
	c.approve(p)
	c.passed(p, 15)
	c.passed(q, 40)
	c.app.close()

	old.run("migrate")
	stop := old.serve()
	want(t, old.call(closeBody, p.key, header("Aegis-Approval-ID", p.approval)), 409, "approval_invalidated")
	vote := func(id string) reply {
		return old.send("POST", old.page, "/api/v1/approvals/"+id+"/vote", managementHost, `{"vote":"approve","reason":"matches_ticket"}`, header("Content-Type", "application/json"),
			header("If-Match", `"1"`), header("Origin", origin), header("X-CSRF-Token", c.rita.csrf), func(r *http.Request) { r.AddCookie(c.rita.cookie) })
	}
	if r := vote(q.approval); r.status != 200 {
		t.Fatalf("the old release cannot approve: %d %s", r.status, r.body)
	}
	c.left(q, 20)
	want(t, old.call(closing("INC-1043", 3), q.key, header("Aegis-Approval-ID", q.approval)), 409, "approval_invalidated")
	key := header("Idempotency-Key", uuid.New().String())
	r := old.call(closing("INC-1044", 1), key)
	want(t, r, 202, "approval_required")
	short := pending{key: key, call: r.json["call_id"].(string), approval: r.json["approval_id"].(string)}
	c.left(short, 5)
	c.passed(short, 2)
	if r := vote(short.approval); r.status != 200 {
		t.Fatalf("the old release cannot approve its own: %d %s", r.status, r.body)
	}
	c.left(short, 3)
	stop()
	c.start()
	c.left(short, 3)
	want(t, c.resume(short, closing("INC-1044", 1)), 409, "approval_invalidated")
	if n := c.tickets.Stats().Requests; n != 0 {
		t.Fatalf("incompatible grants sent %d requests", n)
	}
	c.checkLedger()
}
