package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/internal/evidence"
)

func (l *lab) end() int64 { return int64(l.count(`SELECT max(seq) FROM aegis.events`)) }

// archive exports a range as an operator does.
func (l *lab) archive(after, through int64) string {
	l.t.Helper()
	path := filepath.Join(l.t.TempDir(), "archive.jsonl")
	if err := exported(path, func(w io.Writer) error { return export(l.t.Context(), l.config, after, through, w) }); err != nil {
		l.t.Fatal(err)
	}
	return path
}

// trimmed removes everything through one event: look, archive, check, confirm.
func (w *watched) trimmed(through int64) string {
	w.t.Helper()
	start := int64(w.count(`SELECT coalesce(max(through_seq), 0) FROM aegis.removals`))
	look, err := trimLedger(w.t.Context(), w.config, trim{})
	if err != nil || !strings.Contains(strings.Join(look, " "), fmt.Sprintf("events %d through ", start+1)) {
		w.t.Fatalf("look: %q %v", look, err)
	}
	path, before := w.archive(start, through), w.count(`SELECT count(*) FROM aegis.events`)
	shown, err := trimLedger(w.t.Context(), w.config, trim{archive: path})
	if err != nil || !strings.HasSuffix(shown[len(shown)-1], fmt.Sprintf("--confirm %d", through)) {
		w.t.Fatalf("check: %q %v", shown, err)
	}
	if n := w.count(`SELECT count(*) FROM aegis.events`); n != before {
		w.t.Fatalf("the check changed the ledger from %d to %d events", before, n)
	}
	done, err := trimLedger(w.t.Context(), w.config, trim{archive: path, confirm: through})
	if err != nil || !strings.HasPrefix(done[0], fmt.Sprintf("%d events through %d were removed", through-start, through)) {
		w.t.Fatalf("remove: %q %v", done, err)
	}
	if first := w.count(`SELECT min(seq) FROM aegis.events`); int64(first) != through+1 {
		w.t.Fatalf("the ledger starts with event %d", first)
	}
	return path
}

// M5: the owner archives the oldest events and removes them while Aegis works.
// The rest verifies alone and together with the archives, online and offline,
// and a retry key from that time still sends nothing again.
func TestTrim(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	key := header("Idempotency-Key", "11111111-1111-4111-8111-111111111111")
	old := w.call(getBody, key)
	want(t, old, 200, "completed")
	p := w.ask(closeBody)
	w.approve(p)
	want(t, w.resume(p, closeBody), 200, "completed")
	w.verified(false)
	first := w.end()
	want(t, w.call(getBody), 200, "completed")
	w.verified(false)
	calls := w.calls()
	archives := []string{w.trimmed(first)}

	if n := w.calls(); n != calls {
		t.Errorf("%d calls are left of %d", n, calls)
	}
	if n := w.kinds("ledger.trimmed"); n != 1 {
		t.Errorf("%d events say it", n)
	}
	want(t, w.call(getBody), 200, "completed")
	for _, full := range []bool{false, true} {
		if report, err := w.verifier(false).run(t.Context(), full); err != nil || report.Status != evidence.Verified {
			t.Fatalf("the verifier, full %v: %+v %v", full, report, err)
		}
	}
	w.start() // The gateway of this release starts on it.
	w.listen()
	w.verified(false)

	// A repeat within a day gets the stored answer, and later none.
	sent := w.tickets.Stats().Requests
	if r := w.call(getBody, key); r.status != 200 || r.json["call_id"] != old.json["call_id"] {
		t.Errorf("a repeat: %d %s", r.status, r.body)
	}
	w.rewrite(`UPDATE aegis.calls SET created_at = created_at - interval '25 hours' WHERE id::text = $1`, old.json["call_id"])
	want(t, w.call(getBody, key), 409, "retry_window_elapsed")
	if n := w.tickets.Stats().Requests; n != sent {
		t.Errorf("a repeat was sent %d times", n-sent)
	}
	// The console shows such a call without its events, and never as verified.
	for _, id := range []string{old.json["call_id"].(string), p.call} {
		if status, body := w.verification(id); status != "partial" || !strings.Contains(body, `"events":[]`) {
			t.Errorf("the page of the call: %s %s", status, body)
		}
	}
	// Only a call whose first event is really gone may lack one. Its time carries
	// no signature, and a call that is still open keeps all its events.
	young := w.call(getBody).json["call_id"]
	w.verified(false)
	for name, c := range map[string]struct {
		id  any
		set string
	}{
		"a young call with an old time": {young, `request_id = gen_random_uuid(), created_at = (SELECT min(created_at) FROM aegis.calls)`},
		"an open call without events":   {p.call, `state = 'unknown', reason = 'outcome_unknown'`},
	} {
		w.rewrite(`CREATE TABLE public.kept AS SELECT * FROM aegis.calls`)
		w.rewrite(`UPDATE aegis.calls SET `+c.set+` WHERE id::text = $1`, c.id)
		if n := w.count(`SELECT count(*) FROM aegis.calls c JOIN public.kept k USING (id) WHERE to_jsonb(c) <> to_jsonb(k)`); n != 1 {
			t.Fatalf("%s: %d calls were changed", name, n)
		}
		if status, body := w.verification(c.id.(string)); status != "mismatch" {
			t.Errorf("%s: %s %.300s", name, status, body)
		}
		w.rewrite(`UPDATE aegis.calls c SET state = k.state, reason = k.reason, request_id = k.request_id, created_at = k.created_at FROM public.kept k WHERE k.id = c.id`)
		w.rewrite(`DROP TABLE public.kept`)
	}
	if r := w.otto.do("GET", "/api/v1/events?limit=100", ""); r.status != 200 || !strings.Contains(r.body, "ledger.trimmed") {
		t.Errorf("events: %d %.300s", r.status, r.body)
	}
	w.rewrite(`UPDATE aegis.calls SET reason = 'no_grant' WHERE id::text = $1`, w.call(getBody).json["call_id"])
	changed := w.count(`SELECT count(*) FROM aegis.calls WHERE reason = 'no_grant'`)
	if changed != 1 {
		t.Fatalf("%d calls were changed", changed)
	}

	// A second removal continues the first, and a repeat of it changes nothing.
	w.verified(false)
	second := w.end()
	w.call(getBody)
	w.verified(false)
	archives = append(archives, w.trimmed(second))
	if again, err := trimLedger(t.Context(), w.config, trim{archive: archives[1], confirm: second}); err != nil || !strings.Contains(again[0], "were removed already") {
		t.Errorf("a repeat: %q %v", again, err)
	}
	if n := w.kinds("ledger.trimmed"); n != 1 {
		t.Errorf("%d events about removals are left, want the last one", n)
	}
	want(t, w.call(getBody), 200, "completed")
	w.verified(false)

	// Offline, the archives and the rest are one ledger.
	rest, keys := w.archive(0, 0), []string{w.publicKey()}
	for name, c := range map[string]struct {
		in   []string
		want evidence.Status
	}{
		"everything": {append(slices.Clone(archives), rest), evidence.Verified}, "the rest": {[]string{rest}, evidence.Verified},
		"one is missing": {[]string{archives[0], rest}, evidence.Mismatch}, "another order": {[]string{rest, archives[0]}, evidence.Mismatch},
		"no rest": {archives, evidence.Mismatch}, "no end": {archives[1:], evidence.Mismatch},
	} {
		if report, err := verify(c.in, w.head, keys); err != nil || report.Status != c.want {
			t.Errorf("%s: %+v %v", name, report, err)
		}
	}
	// Without a saved position only a whole ledger gives one.
	if report, _ := verify([]string{w.archive(second+1, 0)}, "", keys); report.Last != nil {
		t.Errorf("a part alone gives a position: %+v", report)
	}
	if report, _ := verify([]string{rest}, "", keys); report.Last == nil || report.Status != evidence.Incomplete {
		t.Errorf("the rest gives no position: %+v", report)
	}

	// Nothing can bring removed events back or build on them.
	if err := export(t.Context(), w.config, first, 0, io.Discard); err == nil || !strings.Contains(err.Error(), "were removed") {
		t.Errorf("an export from a removed event: %v", err)
	}
	keep := filepath.Join(t.TempDir(), "damaged")
	if _, err := repairEvent(t.Context(), w.config, repair{seq: 3, from: archives[0], keep: keep}); err == nil || !strings.Contains(err.Error(), "was removed from the ledger") {
		t.Errorf("the repair of a removed event: %v", err)
	}
}

// M5: nothing is removed that is young, open, unconfirmed or not archived.
func TestTrimIsRefused(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	want(t, w.call(getBody), 200, "completed")
	w.verified(false)
	through := w.end()
	good := w.archive(0, through)
	refused := func(what, text string, in trim) {
		t.Helper()
		lines, err := trimLedger(t.Context(), w.config, in)
		w.refused(what, text, lines, err)
	}
	if lines, err := trimLedger(t.Context(), w.config, trim{age: 30 * 24 * time.Hour}); err != nil || lines[0] != "no event may be removed now, because the next event is not old enough" {
		t.Errorf("young events: %q %v", lines, err)
	}
	refused("young events with an archive", "not old enough", trim{age: 30 * 24 * time.Hour, archive: good, confirm: through})
	if err := runTrim(t.Context(), []string{"--keep-days", "29"}); err == nil || !strings.Contains(err.Error(), "at least 30") {
		t.Errorf("29 days: %v", err)
	}
	refused("no archive", "needs --archive", trim{confirm: through})
	refused("another end", "nothing was changed", trim{archive: good, confirm: through - 1})
	refused("a later archive", "does not start with event 1", trim{archive: w.archive(2, through), confirm: through})

	text := content(t, good)
	changed := filepath.Join(t.TempDir(), "changed")
	for what, with := range map[string]string{
		"a changed event":   strings.Replace(text, `"completed"`, `"complete1"`, 1),
		"a missing event":   text[:strings.LastIndex(text, "\n")],
		"an added event":    text + text[strings.LastIndex(text, "\n"):],
		"only the manifest": text[:strings.Index(text, "\n")],
	} {
		if with == text {
			t.Fatalf("%s: nothing changed", what)
		}
		if err := os.WriteFile(changed, []byte(with+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		refused(what, "the archive is not valid", trim{archive: changed, confirm: through})
	}

	// The verifier has not seen the newest event.
	want(t, w.call(getBody), 200, "completed")
	refused("an unconfirmed event", "the verifier has not confirmed", trim{archive: w.archive(0, w.end()), confirm: w.end()})
	// An open review needs its events.
	p := w.ask(closeBody)
	w.verified(false)
	refused("an open review", "whose outcome is still open", trim{archive: w.archive(0, w.end()), confirm: w.end()})
	w.approve(p)
	want(t, w.resume(p, closeBody), 200, "completed")
	w.verified(false)
	// The ledger holds something else than the archive, and nobody noticed yet.
	// The removal would destroy the proof of it.
	repair := w.damage(3)
	refused("a changed event in the ledger", "does not hold the same events", trim{archive: good, confirm: through})
	if report, _ := w.check(false); report.Status != evidence.Mismatch {
		t.Fatalf("%+v", report)
	}
	refused("a mismatch", "dispatch is frozen", trim{archive: good, confirm: through})
	repair()
	w.verified(false)
	refused("still frozen", "dispatch is frozen", trim{archive: good, confirm: through})
	if err := unfreeze(t.Context(), w.config); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT min(seq) FROM aegis.events`); n != 1 {
		t.Fatalf("the ledger starts with event %d", n)
	}
	w.trimmed(through)
}

// M5: whoever can write to the database but not sign cannot pass off deleted
// events as removed ones.
func TestDeletedStartIsNoRemoval(t *testing.T) {
	for name, claim := range map[string]string{
		"without a record": `SELECT 1`,
		"with a record": `INSERT INTO aegis.removals (tenant_id, through_seq, through_tag, through_at, key_ids)
			SELECT tenant_id, seq, tag, at::timestamptz, ARRAY['0123456789abcdef'] FROM aegis.events WHERE seq = 5`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWatched(t)
			w.verified(true)
			want(t, w.call(getBody), 200, "completed")
			w.verified(false)
			w.rewrite(claim)
			w.rewrite(`DELETE FROM aegis.events WHERE seq <= 5`)
			if name == "with a record" {
				lines, err := recoverCopy(t.Context(), w.config, recovery{head: w.head})
				w.refused("recovery of such a copy", "not intact", lines, err)
			}
			saved := w.saved()
			if report, _ := w.check(false); report.Status != evidence.Mismatch || w.saved() != saved {
				t.Errorf("the verifier: %+v", report)
			}
			want(t, w.call(getBody), 503, "dispatch_frozen")
			w.head = filepath.Join(t.TempDir(), "new.json")
			if report, _ := w.check(true); report.Status != evidence.Mismatch {
				t.Errorf("a new verifier: %+v", report)
			}
			if _, err := os.Stat(w.head); err == nil {
				t.Error("a new verifier trusts it")
			}
		})
	}
	// Only the owner may even say it.
	w := newWatched(t)
	for _, role := range []string{roleEnforce, roleManage} {
		if n := w.count(`SELECT count(*) FROM information_schema.role_table_grants WHERE table_schema = 'aegis' AND table_name = 'removals' AND grantee = $1 AND privilege_type <> 'SELECT'`, role); n != 0 {
			t.Errorf("%s may change removals", role)
		}
	}
}

// M5: a position from before the removal is refused, but does not freeze
// dispatch: the owner removed those events, and nobody forged anything.
func TestPositionBeforeRemoval(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	old := w.saved()
	want(t, w.call(getBody), 200, "completed")
	w.verified(false)
	through := w.end()
	w.call(getBody)
	w.verified(false)
	newest := w.saved()
	w.trimmed(through)
	write(t, w.head, old)
	for _, full := range []bool{false, true} {
		report, err := w.verifier(false).run(t.Context(), full)
		if err == nil || report.Status != evidence.Incomplete || !strings.Contains(err.Error(), "use the newest copy") {
			t.Errorf("full %v: %+v %v", full, report, err)
		}
	}
	want(t, w.call(getBody), 200, "completed")
	write(t, w.head, newest)
	w.verified(false)
}

// M5: the owner removes events while the verifier reads the whole ledger.
func TestTrimDuringWholeCheck(t *testing.T) {
	w := newWatched(t)
	w.fill(1200)
	w.verified(true)
	through := w.end() - 10
	var lines []string
	job := w.job(&lines)
	report, err := job.recent(t.Context(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	job.whole = evidence.Walk(job.trusted, report.Last)
	if _, err := job.piece(t.Context()); err != nil || job.whole == nil || job.whole.At() == nil {
		t.Fatalf("one range: %v", err)
	}
	w.trimmed(through)
	for range 4 {
		if job.whole == nil {
			break
		}
		if _, err := job.piece(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if job.whole != nil || !slices.Contains(lines, "whole verified") || slices.Contains(lines, "whole mismatch") {
		t.Errorf("job %v", lines)
	}
	want(t, w.call(getBody), 200, "completed")
}

// M5: when the answer of the removal is lost, a repeat tells what happened.
func TestTrimLostCommit(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	want(t, w.call(getBody), 200, "completed")
	w.verified(false)
	through := w.end()
	path := w.archive(0, through)
	c := newCutter(t, w.db.Port())
	c.user = roleOwner
	behind := w.config
	behind.Database.Port = c.port
	done := c.cut(lost)
	if lines, err := trimLedger(t.Context(), behind, trim{archive: path, confirm: through}); err == nil || !strings.Contains(err.Error(), "run the same command again") || len(lines) != 0 {
		t.Errorf("%q %v", lines, err)
	}
	finished(t, done)
	// The answer comes also if somebody closed dispatch meanwhile.
	w.rewrite(`UPDATE aegis.tenants SET frozen_at = now(), frozen_reason = 'evidence_mismatch'`)
	defer w.verified(false)
	if lines, err := trimLedger(t.Context(), w.config, trim{archive: path, confirm: through}); err != nil || !strings.Contains(lines[0], "removed already") {
		t.Errorf("a repeat: %q %v", lines, err)
	}
	if n := w.kinds("ledger.trimmed"); n != 1 {
		t.Errorf("%d removals", n)
	}
}

// M5: a command that only looks signs nothing. Whoever can read what the
// database gets could otherwise store a removal or a recovery that nobody
// confirmed.
func TestLookSignsNothing(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	want(t, w.call(getBody), 200, "completed")
	w.verified(false)
	path := w.archive(0, w.end())
	// A sequence keeps its value when a transaction is undone.
	w.exec(`CREATE SEQUENCE public.signed`)
	w.exec(`CREATE FUNCTION public.count_signed() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$ BEGIN PERFORM nextval('public.signed'); RETURN NEW; END $$`)
	w.exec(`CREATE TRIGGER count_signed AFTER INSERT ON aegis.events FOR EACH ROW EXECUTE FUNCTION public.count_signed()`)
	signed := func() int { return w.count(`SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM public.signed`) }
	w.app.close()
	if lines, err := trimLedger(t.Context(), w.config, trim{archive: path}); err != nil || !strings.Contains(lines[0], "is complete") || signed() != 0 {
		t.Errorf("a removal: %d events signed, %q %v", signed(), lines, err)
	}
	if lines, err := recoverCopy(t.Context(), w.config, recovery{head: w.head}); err != nil || !strings.Contains(strings.Join(lines, " "), "1 agents and") || signed() != 0 {
		t.Errorf("a recovery: %d events signed, %q %v", signed(), lines, err)
	}
	if _, err := trimLedger(t.Context(), w.config, trim{archive: path, confirm: w.end()}); err != nil || signed() != 1 {
		t.Errorf("a real removal: %d events signed, %v", signed(), err)
	}
}

// M5: one event with a wrong old time takes no young events with it.
func TestTrimAfterWrongClock(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	clock := func(offset string) {
		w.exec(`CREATE OR REPLACE FUNCTION aegis.lock_head() RETURNS TABLE (seq bigint, tag bytea, key_id text, database_time timestamptz)
			LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$ BEGIN
			PERFORM 1 FROM aegis.audit_heads h WHERE h.tenant_id = aegis.current_tenant() FOR UPDATE;
			RETURN QUERY SELECT h.seq, h.tag, h.key_id, clock_timestamp() - interval '` + offset + `' FROM aegis.audit_heads h WHERE h.tenant_id = aegis.current_tenant(); END $$`)
	}
	clock("400 days")
	want(t, w.call(getBody), 200, "completed")
	clock("0")
	want(t, w.call(getBody), 200, "completed")
	w.verified(false)
	if n := w.count(`SELECT count(*) FROM aegis.events WHERE at < '2026-06'`); n != 2 {
		t.Fatalf("%d old events", n)
	}
	lines, err := trimLedger(t.Context(), w.config, trim{age: 90 * 24 * time.Hour})
	if err != nil || lines[0] != "no event may be removed now, because the next event is not old enough" {
		t.Errorf("%q %v", lines, err)
	}
}

// M5: decisions go on while events are removed, and none is lost.
func TestTrimWhileAgentsWork(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	w.fill(400)
	w.verified(false)
	through := w.end()
	path := w.archive(0, through)
	ctx, stop := context.WithCancel(t.Context())
	made := make(chan int)
	go func() {
		n := 0
		for ctx.Err() == nil {
			if r := w.call(getBody); r.status != 200 {
				t.Errorf("a call meanwhile: %d %s", r.status, r.body)
			}
			n++
		}
		made <- n
	}()
	before := w.calls()
	if _, err := trimLedger(t.Context(), w.config, trim{archive: path, confirm: through}); err != nil {
		t.Error(err)
	}
	stop()
	if n := <-made; n == 0 || w.calls() < before {
		t.Errorf("%d calls meanwhile", n)
	}
	w.verified(false)
}

// M5: a backup from before the removal still holds the old events. After its
// recovery the same archive removes them again.
func TestRestoreFromBeforeRemoval(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	want(t, w.call(getBody), 200, "completed")
	w.verified(false)
	through := w.end()
	restore := w.dump("before")
	path := w.trimmed(through)
	want(t, w.call(getBody), 200, "completed")
	w.verified(false)
	after := w.dump("after")

	w.app.close()
	restore()
	code := w.recovered(w.head)
	if report, err := w.verifier(false).accept(t.Context(), code); err != nil || report.Status != evidence.Verified {
		t.Fatalf("accept: %+v %v", report, err)
	}
	if err := unfreeze(t.Context(), w.config); err != nil {
		t.Fatal(err)
	}
	w.verified(false)
	if _, err := trimLedger(t.Context(), w.config, trim{archive: path, confirm: through}); err != nil {
		t.Fatal(err)
	}
	w.verified(false)

	// The later backup starts after the removal and is recovered in the same way.
	w.app.close()
	after()
	code = w.recovered(w.head)
	if report, err := w.verifier(false).accept(t.Context(), code); err != nil || report.Status != evidence.Verified {
		t.Fatalf("accept the later one: %+v %v", report, err)
	}
}

// M5: a key whose events were all removed still cannot come back.
func TestRemovedKeyStaysRetired(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	first, second := t.TempDir(), newKeys(t)
	for _, name := range []string{fileSigningKey, fileVerifyKey} {
		write(t, filepath.Join(first, name), w.secret(name))
	}
	w.app.close()
	lines, err := rotateSigningKey(t.Context(), w.config, filepath.Join(second, fileSigningKey))
	if err != nil {
		t.Fatal(err)
	}
	_, retired, _ := strings.Cut(lines[1], "forever: ")
	write(t, filepath.Join(w.config.SecretsDir, fileRetiredKeys), retired)
	w.put(second, fileSigningKey, fileVerifyKey)
	w.start()
	w.listen()
	both := []string{filepath.Join(first, fileVerifyKey), filepath.Join(second, fileVerifyKey)}
	if report, err := w.with(both...); err != nil || report.Status != evidence.Verified {
		t.Fatalf("%+v %v", report, err)
	}
	w.call(getBody)
	if report, err := w.with(both...); err != nil || report.Status != evidence.Verified {
		t.Fatalf("%+v %v", report, err)
	}
	through := w.end()
	path := w.archive(0, through)
	if _, err := trimLedger(t.Context(), w.config, trim{archive: path, confirm: through}); err != nil {
		t.Fatal(err)
	}
	if n := w.kinds("audit.key_rotated"); n != 0 {
		t.Fatalf("%d rotations are left", n)
	}
	w.app.close()
	lines, err = rotateSigningKey(t.Context(), w.config, filepath.Join(first, fileSigningKey))
	w.refused("the first key again", "", lines, err)
	// The rest needs the present key only.
	w.start()
	w.listen()
	if report, err := w.with(both[1]); err != nil || report.Status != evidence.Verified {
		t.Errorf("with the present key: %+v %v", report, err)
	}
}

// M5: the release before M5 serves until the first removal and refuses the
// database afterwards, because it would call the ledger damaged.
func TestRollbackBeforeRetention(t *testing.T) {
	binary := buildPrevious(t, beforeMonths)
	var old *previous
	w := newWatched(t, func(c *Config) {
		old = newPrevious(t, binary, func() Config { p := *c; p.CheckpointsRequired, p.Verifier = false, nil; return p }())
	})
	w.verified(true)
	w.app.close()
	old.run("migrate")
	stop := old.serve()
	want(t, old.call(getBody), 200, "completed")
	stop()
	w.start()
	w.listen()
	w.verified(false)
	w.trimmed(w.end())
	w.app.close()
	out, err := exec.CommandContext(t.Context(), binary, "serve", "--config", old.config).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "schema") {
		t.Errorf("the old release after a removal: %v %s", err, out)
	}
}

// M5: a database that fills its space is reported once, and once more when it
// has room again.
func TestSpaceWarning(t *testing.T) {
	c := newReviewed(t, func(c *Config) { c.Database.SpaceGB = 1 })
	database := func() map[string]any {
		return c.otto.do("GET", "/api/v1/health", "").json["database"].(map[string]any)
	}
	if d := database(); d["needs_space"] != false || d["space_bytes"] != float64(1<<30) || d["size_bytes"].(float64) < 1<<20 {
		t.Errorf("%v", d)
	}
	c.app.space.look(t.Context())
	size, real := int64(900<<20), c.app.space.size
	c.app.space.size = func(context.Context) (int64, error) { return size, nil }
	// A removal of events does not make the files smaller, so each step counts.
	for _, mb := range []int64{900, 900, 930, 890, 980, 980, 1100} {
		size = mb << 20
		c.app.space.look(t.Context())
	}
	c.app.space.size = real
	c.app.space.look(t.Context())
	c.app.space.look(t.Context())
	for text, times := range map[string]int{"the database needs more space soon": 4, "the database has enough space again": 1} {
		if n := strings.Count(c.logs.String(), text); n != times {
			t.Errorf("%q is %d times in the log, want %d", text, n, times)
		}
	}
	c.config.Database.SpaceGB = 0
	c.start()
	c.otto = c.as("lab-operator")
	if d := database(); d["space_bytes"] != nil || d["needs_space"] != false || c.app.space != nil {
		t.Errorf("without a configured size: %v", d)
	}
}
