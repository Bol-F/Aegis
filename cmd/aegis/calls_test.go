package main

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/tests/fixtures/tickets"
)

// found reads every page of the calls in one state and returns their IDs.
func (b *browser) found(query string) []string {
	b.l.t.Helper()
	ids, cursor := []string{}, ""
	for range 50 {
		r := b.do("GET", "/api/v1/calls?"+query+cursor, "")
		if r.status != 200 {
			b.l.t.Fatalf("%s: %d %s", query, r.status, r.body)
		}
		for _, item := range r.json["items"].([]any) {
			ids = append(ids, item.(map[string]any)["call_id"].(string))
		}
		next, more := r.json["next_cursor"].(string)
		if more != r.json["has_more"].(bool) {
			b.l.t.Fatalf("%s: has_more and next_cursor disagree: %s", query, r.body)
		}
		if !more {
			return ids
		}
		cursor = "&cursor=" + url.QueryEscape(next)
	}
	b.l.t.Fatal("the pages do not end")
	return nil
}

func (b *browser) finds(query string, want ...string) {
	b.l.t.Helper()
	if got := b.found(query); fmt.Sprint(got) != fmt.Sprint(append([]string{}, want...)) {
		b.l.t.Errorf("%s: got %v, want %v", query, got, want)
	}
}

// U1: the calls that are in a state now, for everyone who may see them.
func TestCallsByState(t *testing.T) {
	c := newReviewed(t)
	ana, oona := c.as("lab-analyst"), c.as("lab-owner")
	lose := func(incident string, version int) pending {
		t.Helper()
		p := c.ask(closing(incident, version))
		c.approve(p)
		if err := c.tickets.SetFault(tickets.FaultDropBefore, 1); err != nil {
			t.Fatal(err)
		}
		want(t, c.resume(p, closing(incident, version)), 504, "outcome_unknown")
		return p
	}
	first, second := lose("INC-1042", 7), lose("INC-1043", 3)
	waiting := c.ask(closing("INC-1044", 1))

	t.Run("roles", func(t *testing.T) {
		for _, b := range []*browser{c.otto, ana, c.rita} { // Rita is an analyst too.
			b.finds("state=unknown", second.call, first.call)
		}
		c.otto.finds("state=unknown&order=oldest", first.call, second.call)
		c.otto.finds("state=pending", waiting.call)
		c.otto.finds("state=failed")
		// Triage-bot belongs to the owner that the seed created.
		oona.finds("state=unknown")
		want(t, c.manage("GET", "/api/v1/calls?state=unknown", ""), 401, "unauthenticated")
		c.exec(`UPDATE aegis.memberships SET status = 'revoked' WHERE role = 'analyst' AND person_id = $1`, c.personID("rita"))
		want(t, c.rita.do("GET", "/api/v1/calls?state=unknown", ""), 403, "forbidden")
		c.exec(`UPDATE aegis.memberships SET status = 'active' WHERE role = 'analyst' AND person_id = $1`, c.personID("rita"))
	})

	t.Run("owner", func(t *testing.T) {
		var before string
		if err := c.db.Admin(t).QueryRow(t.Context(), `SELECT owner_id::text FROM aegis.agents WHERE slug = 'triage-bot'`).Scan(&before); err != nil {
			t.Fatal(err)
		}
		c.exec(`UPDATE aegis.agents SET owner_id = $1 WHERE slug = 'triage-bot'`, c.personID("oona"))
		defer c.exec(`UPDATE aegis.agents SET owner_id = $1 WHERE slug = 'triage-bot'`, before)
		oona.finds("state=unknown", second.call, first.call)
		oona.finds("state=unknown&limit=1", second.call, first.call)
	})

	t.Run("one call", func(t *testing.T) {
		item := c.otto.do("GET", "/api/v1/calls?state=unknown&order=oldest&limit=1", "").json["items"].([]any)[0].(map[string]any)
		detail := c.otto.do("GET", "/api/v1/calls/"+first.call, "").json
		for _, name := range []string{"call_id", "created_at", "completed_at", "state", "reason", "decision", "agent", "owner", "tool", "effect", "resource", "integration_id", "approval_id"} {
			if item[name] != detail[name] || (item[name] == nil && name != "completed_at") {
				t.Errorf("%s is %v in the list and %v on the page", name, item[name], detail[name])
			}
		}
		if item["dispatched_at"] == nil {
			t.Error("the list does not say when the permit was used")
		}
	})

	t.Run("refused", func(t *testing.T) {
		cursor := c.otto.do("GET", "/api/v1/calls?state=unknown&limit=1", "").json["next_cursor"].(string)
		for _, query := range []string{"", "state=", "state=lost", "state=UNKNOWN", "state=unknown&state=failed", "state=unknown,failed", "state=unknown&limit=0", "state=unknown&limit=101", "state=unknown&limit=x",
			"state=unknown&limit=", "state=unknown&order=", "state=unknown&order=random", "state=unknown&cursor=", "state=unknown&cursor=1", "state=unknown&cursor=x_" + first.call, "state=unknown&cursor=1_1",
			"state=unknown&cursor=99999999999999999999_" + first.call, "state=unknown&cursor=9223372036854775807_" + first.call, "state=unknown&cursor=-9223372036854775808_" + first.call,
			"state=unknown&cursor=" + cursor + "&cursor=" + cursor, "state=unknown&tenant=x", "state=unknown&agent=triage-bot",
			// Go drops a pair that it cannot read, so the answer would ignore what was asked.
			"state=unknown&cursor=%zz", "state=unknown&order=oldest;", "state=unknown&tenant=a;b"} {
			want(t, c.otto.do("GET", "/api/v1/calls?"+query, ""), 400, "invalid_request")
		}
	})

	// A review past its deadline is over, even before the sweep has stored it.
	t.Run("overdue", func(t *testing.T) {
		c.overdue(waiting)
		c.otto.finds("state=pending")
		c.otto.finds("state=expired", waiting.call)
		item := c.otto.do("GET", "/api/v1/calls?state=expired", "").json["items"].([]any)[0].(map[string]any)
		if item["state"] != "expired" || item["reason"] != "approval_expired" {
			t.Errorf("before the sweep: %v", item)
		}
		approved := c.ask(closing("INC-1045", 1))
		c.approve(approved)
		c.otto.finds("state=approved", approved.call)
		c.overdue(approved)
		c.otto.finds("state=approved")
		if err := c.app.core.SweepReviews(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := c.otto.found("state=expired&limit=1"); len(got) != 2 {
			t.Errorf("after the sweep: %v", got)
		}
	})

	// The list says what is true now. The feed keeps the old event.
	t.Run("settled between pages", func(t *testing.T) {
		page := c.otto.do("GET", "/api/v1/calls?state=unknown&order=oldest&limit=1", "")
		want(t, c.otto.do("POST", "/api/v1/calls/"+first.call+"/reconcile", `{"effect":"no_effect","receipt_ref":"checked-1"}`), 200, "no_effect")
		c.otto.finds("state=unknown&order=oldest&cursor="+page.json["next_cursor"].(string), second.call)
		c.otto.finds("state=unknown", second.call)
		c.otto.finds("state=reconciled", first.call)
	})
}

// U1: calls with the same time are neither lost nor repeated between pages.
func TestCallPagesWithEqualTimes(t *testing.T) {
	l := newLab(t)
	for range 7 {
		l.call(closeBody)
	}
	b := l.signIn()
	l.rewrite(`UPDATE aegis.calls SET created_at = date_trunc('second', created_at) + interval '1 microsecond' WHERE id IN (SELECT id FROM aegis.calls ORDER BY id LIMIT 5)`)
	l.rewrite(`UPDATE aegis.calls SET created_at = (SELECT min(created_at) FROM aegis.calls)`)
	for _, order := range []string{"newest", "oldest"} {
		all := b.found("state=denied&order=" + order)
		if len(all) != 7 {
			t.Fatalf("%s: %d calls", order, len(all))
		}
		for _, limit := range []int{1, 2, 3, 7} {
			b.finds(fmt.Sprintf("state=denied&order=%s&limit=%d", order, limit), all...)
		}
	}
	newest, oldest := b.found("state=denied"), b.found("state=denied&order=oldest")
	for i, id := range newest {
		if oldest[len(oldest)-1-i] != id {
			t.Fatalf("one order is not the other reversed: %v and %v", newest, oldest)
		}
	}
}

// U1: a second tenant sees none of the calls and refuses a cursor of the first.
func TestCallsOfAnotherTenant(t *testing.T) {
	l := newLab(t)
	l.call(closeBody)
	l.call(getBody)
	cursor := l.signIn().do("GET", "/api/v1/calls?state=denied&limit=1", "").json["next_cursor"].(string)
	theirs := l.neighbour()
	theirs.start()
	b := theirs.signIn()
	b.finds("state=denied")
	want(t, b.do("GET", "/api/v1/calls?state=denied&cursor="+url.QueryEscape(cursor), ""), 400, "invalid_request")
	mine := theirs.call(closeBody).json["call_id"].(string)
	b.finds("state=denied", mine)
	if got := l.signIn().found("state=denied"); len(got) != 2 || strings.Contains(fmt.Sprint(got), mine) {
		t.Errorf("the first tenant sees %v", got)
	}
}

// U1: a developer whose agents have few calls does not make one request read
// the whole history, and still finds every call by going on.
func TestCallsOfAnOwnerInALongHistory(t *testing.T) {
	c := newReviewed(t)
	oona := c.as("lab-owner")
	created := c.otto.do("POST", "/api/v1/agents", `{"name":"quiet-bot","owner_id":"`+c.personID("oona")+`"}`)
	if created.status != 201 {
		t.Fatalf("%d %s", created.status, created.body)
	}
	c.call(getBody)
	var columns string
	if err := c.db.Admin(t).QueryRow(t.Context(), `SELECT string_agg(quote_ident(column_name), ', ') FROM information_schema.columns WHERE table_schema = 'aegis' AND table_name = 'calls'
		AND is_generated = 'NEVER' AND column_name NOT IN ('id', 'retry_digest', 'created_at', 'state', 'decision', 'completed_at', 'dispatched_at', 'receipt_ref')`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	// Sixty calls share each time, so a page also ends between equal times.
	c.rewrite(`INSERT INTO aegis.calls (id, retry_digest, created_at, completed_at, state, decision, ` + columns + `) SELECT gen_random_uuid(), sha256(convert_to(g::text, 'UTF8')), date_trunc('minute', now()) - (g / 60 + 1) * interval '1 minute', now(), 'denied', 'deny', ` + columns + `
		FROM (SELECT * FROM aegis.calls LIMIT 1) one, generate_series(1, 120000) g`)
	c.rewrite(`UPDATE aegis.calls SET agent_id = (SELECT id FROM aegis.agents WHERE slug = 'quiet-bot') WHERE id IN (
		(SELECT id FROM aegis.calls WHERE state = 'denied' ORDER BY created_at DESC, id DESC LIMIT 1) UNION (SELECT id FROM aegis.calls WHERE state = 'denied' ORDER BY created_at DESC, id DESC OFFSET 49998 LIMIT 4)
		UNION (SELECT id FROM aegis.calls WHERE state = 'denied' ORDER BY created_at, id LIMIT 1))`)
	rows, err := c.db.Admin(t).Query(t.Context(), `SELECT c.id::text FROM aegis.calls c JOIN aegis.agents a ON a.id = c.agent_id WHERE a.slug = 'quiet-bot' ORDER BY c.created_at DESC, c.id DESC`)
	if err != nil {
		t.Fatal(err)
	}
	own, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(own) != 6 {
		t.Fatalf("%d calls of the owner, %v", len(own), err)
	}
	for _, limit := range []string{"1", "2", "50"} {
		oona.finds("state=denied&limit="+limit, own...)
	}
	slices.Reverse(own)
	oona.finds("state=denied&order=oldest", own...)

	page := oona.do("GET", "/api/v1/calls?state=denied", "")
	if items := page.json["items"].([]any); len(items) != 3 || page.json["has_more"] != true {
		t.Errorf("the first page examined more than 50,000 calls: %d items, has_more %v", len(items), page.json["has_more"])
	}
	// This page ends at a call of somebody else, and its cursor must not say which.
	cursor := page.json["next_cursor"].(string)
	var foreign string
	var at time.Time
	if err := c.db.Admin(t).QueryRow(t.Context(), `SELECT id::text, created_at FROM aegis.calls WHERE state = 'denied' ORDER BY created_at DESC, id DESC LIMIT 1 OFFSET 49999`).Scan(&foreign, &at); err != nil {
		t.Fatal(err)
	}
	id := uuid.MustParse(foreign)
	decoded, _ := base64.RawURLEncoding.DecodeString(cursor)
	for _, form := range []string{cursor, string(decoded)} {
		if strings.Contains(form, foreign) || strings.Contains(form, string(id[:])) || strings.Contains(form, strconv.FormatInt(at.UnixMicro(), 10)) {
			t.Errorf("the cursor names a call of another owner: %s", cursor)
		}
	}
	// Nobody chooses a position, and a cursor works only for the list and the person it was made for.
	forged := strconv.FormatInt(at.UnixMicro(), 10) + "_" + foreign
	for query, b := range map[string]*browser{"state=denied&cursor=" + forged: oona, "state=denied&order=oldest&cursor=" + cursor: oona, "state=expired&cursor=" + cursor: oona, "state=denied&cursor=" + cursor: c.otto} {
		want(t, b.do("GET", "/api/v1/calls?"+query, ""), 400, "invalid_request")
	}
	// Other people read an index that ends after one page, so theirs is full.
	if page := c.otto.do("GET", "/api/v1/calls?state=denied", ""); len(page.json["items"].([]any)) != 50 {
		t.Errorf("the operator got %d calls", len(page.json["items"].([]any)))
	}
}
