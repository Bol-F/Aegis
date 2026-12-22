package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/internal/evidence"
)

func (w *watched) verification(call string) (status string, body string) {
	w.t.Helper()
	r := w.otto.do("GET", "/api/v1/calls/"+call, "")
	if r.status != 200 {
		w.t.Fatalf("call: %d %s", r.status, r.body)
	}
	return r.json["verification"].(map[string]any)["status"].(string), r.body
}

// Events that were confirmed once are checked again.
func TestConfirmedHistory(t *testing.T) {
	for name, change := range map[string]string{
		"edited":  `UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"no_grant"') WHERE seq = $1`,
		"deleted": `DELETE FROM aegis.events WHERE seq = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWatched(t)
			w.verified(true)
			r := w.call(getBody)
			call := r.json["call_id"].(string)
			w.call(getBody)
			w.verified(false)
			if status, body := w.verification(call); status != "verified" || strings.Contains(body, `"verified":false`) {
				t.Fatalf("before: %s %s", status, body)
			}
			seq := w.count(`SELECT max(seq) FROM aegis.events WHERE call_id = $1`, call)
			w.rewrite(change, seq)
			if name == "edited" {
				// The page does not wait for the verifier.
				if status, body := w.verification(call); status != "mismatch" || !strings.Contains(body, `"verified":false`) {
					t.Errorf("after the change: %s %s", status, body)
				}
			}
			w.call(getBody)
			// Only the newer events are valid, so a full run has to find it.
			if report, err := w.verifier(false).run(t.Context(), false); err != nil || report.Status != evidence.Verified {
				t.Fatalf("partial run: %+v %v", report, err)
			}
			before, err := os.ReadFile(w.head)
			if err != nil {
				t.Fatal(err)
			}
			report, _ := w.check(false)
			if report.Status != evidence.Mismatch || report.BadSeq != int64(seq) {
				t.Fatalf("full run: %+v, changed %d", report, seq)
			}
			if after, _ := os.ReadFile(w.head); !bytes.Equal(before, after) {
				t.Error("the saved position moved")
			}
			want(t, w.call(getBody), 503, "dispatch_frozen")
		})
	}
}

// The record of a call carries no signature, so it is compared with its events.
func TestChangedRecord(t *testing.T) {
	c := newReviewed(t)
	id := c.call(getBody).json["call_id"].(string)
	status := func() any {
		return c.otto.do("GET", "/api/v1/calls/"+id, "").json["verification"].(map[string]any)["status"]
	}
	if got := status(); got != "none" {
		t.Fatalf("before: %v", got)
	}
	for _, change := range []string{`reason = 'no_grant'`, `state = 'failed'`, `state = 'denied', decision = 'deny', dispatched_at = NULL`} {
		c.rewrite(`UPDATE aegis.calls SET `+change+` WHERE id = $1`, id)
		if got := status(); got != "mismatch" {
			t.Errorf("%s: %v", change, got)
		}
		c.rewrite(`UPDATE aegis.calls SET state = 'succeeded', decision = 'allow', reason = 'completed', dispatched_at = created_at WHERE id = $1`, id)
	}
	if got := status(); got != "none" {
		t.Errorf("after the repair: %v", got)
	}

	// Every other fact of the page is compared as well, here for a call with a
	// review and a receipt.
	p := c.ask(closeBody)
	c.approve(p)
	if r := c.resume(p, closeBody); r.status != 200 {
		t.Fatalf("resume: %d %s", r.status, r.body)
	}
	id = p.call
	c.exec(`CREATE TABLE public.kept AS SELECT * FROM aegis.calls WHERE id = '` + id + `'`)
	if got := status(); got != "none" {
		t.Fatalf("before: %v", got)
	}
	for _, change := range []string{
		`resource = 'INC-9999'`, `receipt_ref = 'forged-receipt'`, `receipt_ref = NULL`,
		`safe_summary = jsonb_set(safe_summary, '{incident_id}', '"INC-9999"')`, `safe_summary = safe_summary || '{"note": "x"}'`,
		`tool = 'incident.get'`, `effect = 'read'`, `policy_revision = 1`, `integration_revision = 1`, `matched_rules = '{other}'`,
		`request_id = gen_random_uuid()`, `credential_id = (SELECT id FROM aegis.credentials WHERE principal_type = 'reader')`,
	} {
		c.rewrite(`UPDATE aegis.calls SET `+change+` WHERE id = $1`, id)
		if got := status(); got != "mismatch" {
			t.Errorf("%s: %v", change, got)
		}
		c.rewrite(`DELETE FROM aegis.calls WHERE id = $1`, id)
		c.rewrite(`INSERT INTO aegis.calls SELECT * FROM public.kept`)
		if got := status(); got != "none" {
			t.Fatalf("%s: %v after the repair", change, got)
		}
	}
}

// A long ledger is confirmed in several ranges and reported once.
func TestLongLedger(t *testing.T) {
	w := newWatched(t)
	w.grant(w.otto, denyClose)
	for range 1100 {
		w.call(closeBody)
	}
	w.verified(true)
	if n := w.count(`SELECT count(*) FROM aegis.checkpoints`); n != 1 {
		t.Errorf("%d reports", n)
	}
	w.call(closeBody)
	w.verified(false)
	if n, end := w.count(`SELECT max(seq) FROM aegis.checkpoints`), w.count(`SELECT max(seq) FROM aegis.events`); n != end {
		t.Errorf("confirmed %d of %d", n, end)
	}
}

func TestSchedule(t *testing.T) {
	now := time.Now()
	s := schedule{every: time.Minute, fullEvery: 24 * time.Hour}
	step := func(what string, after time.Duration, wantFull bool, status evidence.Status, err error, wantPause time.Duration) {
		t.Helper()
		now = now.Add(after)
		full := s.full(now)
		if pause := s.ran(now, full, status, err); full != wantFull || pause != wantPause {
			t.Errorf("%s: full %v, pause %s", what, full, pause)
		}
	}
	lost := errors.New("unreachable")
	step("start", 0, true, evidence.Incomplete, lost, time.Minute)
	step("still not checked", time.Minute, true, evidence.Verified, nil, time.Minute)
	step("next", time.Minute, false, evidence.Verified, nil, time.Minute)
	step("next day", 24*time.Hour, true, evidence.Verified, nil, time.Minute)
	step("mismatch that nobody heard", time.Minute, false, evidence.Mismatch, lost, reportRetry)
	step("again", reportRetry, true, evidence.Mismatch, nil, time.Minute)
	step("the newer events alone do not count", time.Minute, true, evidence.Verified, nil, time.Minute)
	step("back to normal", time.Minute, false, evidence.Verified, nil, time.Minute)
}

// An existing head is checked and never replaced by another history.
func TestSavedHead(t *testing.T) {
	l := newLab(t)
	l.call(closeBody)
	dir := t.TempDir()
	file, head := filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "head.json")
	run := func() error {
		t.Helper()
		var out bytes.Buffer
		if err := export(t.Context(), l.config, 0, &out); err != nil {
			t.Fatal(err)
		}
		write(t, file, strings.TrimSpace(out.String()))
		return runVerify([]string{"--in", file, "--save-head", head, "--key", l.publicKey()})
	}
	status := func(err error) int {
		if e, ok := errors.AsType[*exitError](err); ok {
			return e.code
		}
		return 0
	}
	if err := run(); status(err) != evidence.Incomplete.ExitCode() {
		t.Fatalf("the first head: %v", err)
	}
	l.call(closeBody)
	if err := run(); err != nil {
		t.Fatalf("a longer history: %v", err)
	}
	saved, err := os.ReadFile(head)
	if err != nil {
		t.Fatal(err)
	}
	// Go back one event and continue differently. Every signature is valid.
	l.rewrite(`DELETE FROM aegis.events WHERE seq = (SELECT max(seq) FROM aegis.events)`)
	l.rewrite(`UPDATE aegis.audit_heads h SET seq = e.seq, tag = e.tag FROM aegis.events e WHERE e.tenant_id = h.tenant_id AND e.seq = (SELECT max(seq) FROM aegis.events)`)
	l.call(closeBody)
	l.call(closeBody)
	if err := run(); status(err) != evidence.Mismatch.ExitCode() {
		t.Errorf("another history: %v", err)
	}
	if now, _ := os.ReadFile(head); !bytes.Equal(saved, now) {
		t.Error("the saved head was replaced")
	}
	other := filepath.Join(dir, "other.json")
	write(t, other, string(saved))
	if err := runVerify([]string{"--in", file, "--head", other, "--save-head", head, "--key", l.publicKey()}); err == nil || !strings.Contains(err.Error(), "--save-head") {
		t.Errorf("a second head that nobody checks: %v", err)
	}
	old, err := loadHead(head)
	if err != nil {
		t.Fatal(err)
	}
	old.Tag = strings.Repeat("ab", evidence.TagSize)
	if err := saveHead(head, *old); err == nil {
		t.Error("another event of the same sequence was accepted")
	}
}

// The ledger shows who was added and that a sign-in identity changed.
func TestIdentityEvidence(t *testing.T) {
	c := newConnected(t)
	last := func() string {
		t.Helper()
		var out string
		if err := c.db.Admin(t).QueryRow(t.Context(), `SELECT payload -> 'safe_summary' FROM aegis.events WHERE kind = 'membership.changed' AND payload -> 'safe_summary' ? 'change' ORDER BY seq DESC LIMIT 1`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	c.apply(c.person("nora", "Nora New", "lab-stranger", "active", ""))
	created := last()
	if !strings.Contains(created, `"change": "created"`) || !strings.Contains(created, c.personID("nora")) {
		t.Errorf("created: %s", created)
	}
	c.apply(c.person("nora", "Nora Newer", "someone-else", "active", ""))
	changed := last()
	if !strings.Contains(changed, `"change": "name,identity"`) || !strings.Contains(changed, `"identity_before"`) {
		t.Errorf("changed: %s", changed)
	}
	// Another key would write digests that no earlier event can confirm.
	key := filepath.Join(c.config.SecretsDir, fileBindingKey)
	kept := c.secret(fileBindingKey)
	write(t, key, strings.Repeat("ab", 32))
	file := filepath.Join(t.TempDir(), "changes.json")
	write(t, file, `{"people":[{"slug":"nora","display_name":"Nora","issuer":"","subject":"","status":"active","roles":[]}]}`)
	if _, err := apply(t.Context(), c.config, file); err == nil || !strings.Contains(err.Error(), "binding key") || last() != changed {
		t.Errorf("a different binding key was used: %v", err)
	}
	write(t, key, kept)
	if strings.Contains(changed+created, "lab-stranger") || strings.Contains(changed, "someone-else") || strings.Contains(changed, "Nora") {
		t.Errorf("the ledger names the identity: %s", changed)
	}
}

// One page of the feed examines a bounded part of the ledger, and following
// the cursors still finds every match.
func TestFeedWindow(t *testing.T) {
	c := newReviewed(t)
	first := c.call(getBody).json["call_id"].(string)
	quiet := c.as("lab-owner")
	c.rewrite(`INSERT INTO aegis.events (tenant_id, seq, payload, tag)
		SELECT h.tenant_id, h.seq + n, jsonb_build_object('schema', 'aegis.event.v1', 'tenant_id', h.tenant_id, 'seq', (h.seq + n)::text, 'event_id', gen_random_uuid(),
			'at', '2099-01-01T00:00:00.' || lpad(n::text, 6, '0') || 'Z', 'kind', 'request.rejected', 'actor_type', 'system', 'tool', 'other.tool', 'safe_summary', '{}'::jsonb), h.tag
		FROM aegis.audit_heads h, generate_series(1, 120000) n`)
	c.exec(`ANALYZE aegis.events`)
	end := c.count(`SELECT max(seq) FROM aegis.events`)
	follow := func(b *browser, query, cursor, field string) (pages, found int) {
		t.Helper()
		for more := true; more; pages++ {
			started := time.Now()
			r := b.do("GET", "/api/v1/events?"+query+cursor, "")
			if r.status != 200 || pages > 9 {
				t.Fatalf("%s: page %d: %d %s", query, pages, r.status, r.body)
			}
			if took := time.Since(started); took > 1500*time.Millisecond {
				t.Errorf("%s: page %d took %s", query, pages, took)
			}
			if strings.Contains(r.body, first) {
				found++
			}
			if more = r.json["has_more"].(bool); more {
				cursor = "&" + field + "=" + r.json["next_"+field].(string)
			}
		}
		return pages, found
	}
	for query, wantPages := range map[string]int{
		"tool=incident.get":                  3, // The match is older than two full windows.
		"tool=incident.get&agent=triage-bot": 1, // The index leads straight to it.
		"to=2098-01-01T00:00:00Z&limit=100":  1,
		"call_id=" + first:                   1,
	} {
		if pages, found := follow(c.otto, query, "", "before_seq"); found == 0 || pages != wantPages {
			t.Errorf("%s: %d pages, found on %d", query, pages, found)
		}
	}
	if pages, found := follow(c.otto, "tool=incident.get", "&after_seq=0", "after_seq"); found != 1 || pages != 3 {
		t.Errorf("forward: %d pages, found on %d", pages, found)
	}
	// A developer without any events gets an answer at once.
	if pages, found := follow(quiet, "limit=50", "", "before_seq"); found != 0 || pages != 1 {
		t.Errorf("quiet developer: %d pages, %d found", pages, found)
	}
	// A poll that starts from an older page must not skip what lies between.
	page := c.otto.do("GET", "/api/v1/events?limit=5&before_seq=10", "")
	if got := page.json["next_after_seq"]; got != "9" {
		t.Errorf("next_after_seq is %v of %d", got, end)
	}
	if r := c.otto.do("GET", "/api/v1/events", ""); r.json["next_after_seq"] != fmt.Sprint(end) {
		t.Errorf("newest page: %v, want %d", r.json["next_after_seq"], end)
	}
}
