package main

import (
	"bytes"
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
		if err := export(t.Context(), w.config, 0, &out); err != nil {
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
	if line, err := repairEvent(t.Context(), w.config, repair{5, good, file("none")}); err != nil || !strings.Contains(line, "intact") {
		t.Errorf("an intact event: %q %v", line, err)
	}

	for name, damage := range map[string]string{
		"a changed event": `UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"changed"') WHERE seq = $1`,
		"a changed tag":   `UPDATE aegis.events SET tag = decode(repeat('ab', 64), 'hex') WHERE seq = $1`,
		"a missing event": `DELETE FROM aegis.events WHERE seq = $1`,
	} {
		w.rewrite(damage, 5)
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
		if _, err := os.Stat(keep); (err == nil) != (name != "a missing event") {
			t.Errorf("%s: the damaged event was kept: %v", name, err == nil)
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
	if n := w.kinds("ledger.repaired"); n != 3 {
		t.Errorf("%d repairs", n)
	}

	// Two neighbours, and the last event.
	end := w.count(`SELECT max(seq) FROM aegis.events`)
	good = save("later.ndjson")
	for _, seq := range []int{7, 8, end} {
		w.rewrite(`UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"changed"') WHERE seq = $1`, seq)
	}
	for i, seq := range []int{7, 8, end} {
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
	w.as("lab-reviewer")
	w.as("lab-operator")
	w.as("lab-operator")
	w.as("lab-operator")
	w.as("lab-operator")
	w.as("lab-operator")
	if n := w.count(`SELECT max(seq) FROM aegis.events`); n <= fork {
		t.Fatalf("the ledger has %d events, the other history %d", n, fork)
	}
	w.rewrite(`UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"changed"') WHERE seq = $1`, fork)
	refuse("an event of another history", "does not follow", repair{int64(fork), other, file("fork")})
}
