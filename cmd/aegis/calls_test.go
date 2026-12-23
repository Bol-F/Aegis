package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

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
			"state=unknown&cursor=" + cursor + "&cursor=" + cursor, "state=unknown&tenant=x", "state=unknown&agent=triage-bot"} {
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

// U1: a second tenant sees none of the calls, even with a cursor of the first.
func TestCallsOfAnotherTenant(t *testing.T) {
	l := newLab(t)
	l.call(closeBody)
	l.call(getBody)
	cursor := l.signIn().do("GET", "/api/v1/calls?state=denied&limit=1", "").json["next_cursor"].(string)
	theirs := l.neighbour()
	theirs.start()
	b := theirs.signIn()
	b.finds("state=denied")
	b.finds("state=denied&cursor=" + url.QueryEscape(cursor))
	b.finds("state=denied&order=oldest&cursor=" + url.QueryEscape(cursor))
	mine := theirs.call(closeBody).json["call_id"].(string)
	b.finds("state=denied", mine)
	if got := l.signIn().found("state=denied"); len(got) != 2 || strings.Contains(fmt.Sprint(got), mine) {
		t.Errorf("the first tenant sees %v", got)
	}
}
