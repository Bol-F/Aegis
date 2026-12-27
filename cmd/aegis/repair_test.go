package main

import (
	"bytes"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/evidence"
)

// M2.7: one damaged event comes back from an export. Nothing is signed again,
// and nothing else than the original is accepted.
func TestRepair(t *testing.T) {
	w := newWatched(t)
	want(t, w.call(getBody), 503, "awaiting_checkpoint")
	w.verified(true)
	dir := t.TempDir()
	file := func(name string) string { return filepath.Join(dir, name) }
	save := func(name string) string {
		t.Helper()
		var out bytes.Buffer
		if err := export(t.Context(), w.config, 0, 0, &out); err != nil {
			t.Fatal(err)
		}
		write(t, file(name), strings.TrimSpace(out.String()))
		return file(name)
	}
	good := save("good.ndjson")
	last := w.count(`SELECT max(seq) FROM aegis.events`)
	refuse := func(what, want string, in repair) {
		t.Helper()
		n := w.count(`SELECT max(seq) FROM aegis.events`)
		line, err := repairEvent(t.Context(), w.config, in)
		w.refused(what, want, strings.Fields(line), err)
		if w.count(`SELECT max(seq) FROM aegis.events`) != n {
			t.Errorf("%s added an event", what)
		}
	}
	if line, err := repairEvent(t.Context(), w.config, repair{5, good, file("none")}); err != nil || !strings.Contains(line, "original already") {
		t.Errorf("an intact event: %q %v", line, err)
	}

	for name, damage := range map[string]string{
		"a changed event": `UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"changed"') WHERE seq = $1`,
		"a changed tag":   `UPDATE aegis.events SET tag = decode(repeat('ab', 64), 'hex') WHERE seq = $1`,
		// An export line of this would hold its first 1024 bytes.
		"an event with a tag of its own": `UPDATE aegis.events SET payload = payload || jsonb_build_object('tag', '00', 'reason', repeat('x', 5000)) WHERE seq = $1`,
		"a missing event":                `DELETE FROM aegis.events WHERE seq = $1`,
	} {
		w.rewrite(damage, 5)
		var damaged string
		if err := w.db.Admin(t).QueryRow(t.Context(), `SELECT coalesce(max(payload::text), '') FROM aegis.events WHERE seq = 5`).Scan(&damaged); err != nil {
			t.Fatal(err)
		}
		if report, _ := w.check(false); report.Status != evidence.Mismatch || report.BadSeq != 5 {
			t.Fatalf("%s: %+v", name, report)
		}
		want(t, w.call(getBody), 503, "dispatch_frozen")
		keep := file(strings.ReplaceAll(name, " ", "-"))
		refuse("no such event in the export", "does not hold event", repair{int64(last) + 1, good, keep})
		forged := file("forged.ndjson")
		write(t, forged, strings.Replace(content(t, good), `"seq":"5"`, `"seq":"5","reason":"x"`, 1))
		write(t, forged, strings.ReplaceAll(content(t, good), `"actor_type":"offline_operator"`, `"actor_type":"person"`))
		refuse("a changed export", "no valid signature", repair{5, forged, keep})
		if name != "a missing event" {
			write(t, file("taken"), "x")
			refuse("an existing file", "must name a new file", repair{5, good, file("taken")})
		}
		line, err := repairEvent(t.Context(), w.config, repair{5, good, keep})
		if err != nil || !strings.Contains(line, "original again") {
			t.Fatalf("%s: %q %v", name, line, err)
		}
		var kept struct {
			Seq    string `json:"seq"`
			Stored []byte `json:"stored_base64"`
			Tag    string `json:"tag"`
		}
		if data, err := os.ReadFile(keep); name == "a missing event" {
			if !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s was kept: %v", name, err)
			}
		} else if err := json.Unmarshal(data, &kept, json.RejectUnknownMembers(true)); err != nil || string(kept.Stored) != damaged || len(kept.Tag) != 128 {
			t.Errorf("%s: the kept copy is not complete: %v %d of %d bytes", name, err, len(kept.Stored), len(damaged))
		}
		if err := unfreeze(t.Context(), w.config); err == nil {
			t.Errorf("%s: dispatch opened before the next check", name)
		}
		w.verified(false)
		if err := unfreeze(t.Context(), w.config); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		w.verified(false)
		want(t, w.call(getBody), 200, "completed")
	}
	if n := w.kinds("ledger.repaired"); n != 4 {
		t.Errorf("%d repairs", n)
	}

	// Two neighbours, and the last event.
	end := w.count(`SELECT max(seq) FROM aegis.events`)
	good = save("later.ndjson")
	for _, seq := range []int{7, 8, end} {
		w.rewrite(`UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"changed"') WHERE seq = $1`, seq)
	}
	refuse("a damaged event after it", "repair event 8 first", repair{7, good, file("early")})
	for i, seq := range []int{end, 8, 7} {
		if _, err := repairEvent(t.Context(), w.config, repair{int64(seq), good, file("neighbour" + string(rune('a'+i)))}); err != nil {
			t.Fatal(err)
		}
	}
	w.verified(false)

	// Another history of the same installation has valid signatures too.
	restore := w.dump("fork")
	w.as("lab-analyst")
	want(t, w.call(getBody), 200, "completed")
	other := save("other.ndjson")
	fork := w.count(`SELECT max(seq) FROM aegis.events`)
	restore()
	for w.count(`SELECT max(seq) FROM aegis.events`) < fork {
		w.as("lab-reviewer")
	}
	if n := w.count(`SELECT max(seq) FROM aegis.events`); n != fork {
		t.Fatalf("the ledger has %d events, the other history %d", n, fork)
	}
	damage := `UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"changed"') WHERE seq = $1`
	good = save("this.ndjson")
	w.rewrite(damage, fork)
	refuse("the last event of another history", "does not end with this event", repair{int64(fork), other, file("fork")})
	if _, err := repairEvent(t.Context(), w.config, repair{int64(fork), good, file("last")}); err != nil {
		t.Fatal(err)
	}
	refuse("an event of another history", "another history", repair{int64(fork), other, file("fork")})
	w.rewrite(damage, fork)
	refuse("a damaged event of another history", "another history", repair{int64(fork), other, file("fork")})
	// The event of the other history is authentic, but it does not belong here.
	keys, err := w.config.auditKeys()
	if err != nil {
		t.Fatal(err)
	}
	original, err := evidence.Find(strings.NewReader(content(t, other)), keys, w.config.TenantID, int64(fork))
	if err != nil {
		t.Fatal(err)
	}
	w.rewrite(`UPDATE aegis.events SET payload = $2::jsonb, tag = $3 WHERE seq = $1`, fork, string(original.Payload), original.Tag)
	if line, err := repairEvent(t.Context(), w.config, repair{int64(fork), good, file("swapped")}); err != nil || !strings.Contains(line, "original again") {
		t.Errorf("an authentic event in the wrong ledger: %q %v", line, err)
	}
	w.verified(false)
}
