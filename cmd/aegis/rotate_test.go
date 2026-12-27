package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/evidence"
)

// newKeys makes a second set of secret files, as an operator does.
func newKeys(t *testing.T) (dir string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "new")
	if _, err := createSecrets(dir, true); err != nil {
		t.Fatal(err)
	}
	return dir
}

// put copies a secret file from another set over the present one.
func (l *lab) put(dir string, names ...string) {
	l.t.Helper()
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			l.t.Fatal(err)
		}
		write(l.t, filepath.Join(l.config.SecretsDir, name), strings.TrimSpace(string(data)))
	}
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func (l *lab) refused(what, want string, lines []string, err error) {
	l.t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) || len(lines) != 0 {
		l.t.Errorf("%s: %q %v, want %q", what, lines, err, want)
	}
}

// with checks the whole ledger with these public keys.
func (w *watched) with(keys ...string) (evidence.Report, error) {
	w.t.Helper()
	v := w.verifier(false)
	trusted, err := loadPublicKeys(keys)
	if err != nil {
		w.t.Fatal(err)
	}
	v.trusted = trusted
	return v.run(w.t.Context(), true)
}

// M2.7: the ledger goes on under a new signing key. Old events still verify
// with the old public key, and no step in between loses anything.
func TestRotateSigningKey(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	old := w.call(getBody)
	want(t, old, 200, "completed")
	oldSet, newSet := t.TempDir(), newKeys(t)
	for _, name := range []string{fileSigningKey, fileVerifyKey} {
		write(t, filepath.Join(oldSet, name), w.secret(name))
	}
	oldKey, newKey := filepath.Join(oldSet, fileVerifyKey), filepath.Join(newSet, fileVerifyKey)
	next := filepath.Join(newSet, fileSigningKey)
	restore := w.dump("before")

	lines, err := rotateSigningKey(t.Context(), w.config, next)
	w.refused("with a gateway", "stop every gateway", lines, err)
	w.app.close()
	// Any other file with 32 bytes would pass for a key, even the public one.
	lines, err = rotateSigningKey(t.Context(), w.config, newKey)
	w.refused("the public key", "must be in a file named audit_signing.key", lines, err)
	mixed := t.TempDir()
	write(t, filepath.Join(mixed, fileSigningKey), content(t, newKey))
	lines, err = rotateSigningKey(t.Context(), w.config, filepath.Join(mixed, fileSigningKey))
	w.refused("a key without its public key", "needs its own audit_verify.pub", lines, err)
	write(t, filepath.Join(mixed, fileVerifyKey), content(t, newKey))
	lines, err = rotateSigningKey(t.Context(), w.config, filepath.Join(mixed, fileSigningKey))
	w.refused("the public key under the name of the other", "needs its own audit_verify.pub", lines, err)
	if n := w.kinds("audit.key_rotated"); n != 0 {
		t.Fatalf("%d rotations", n)
	}
	if lines, err = rotateSigningKey(t.Context(), w.config, next); err != nil || !strings.HasPrefix(lines[0], "the audit key is now ") {
		t.Fatalf("%q %v", lines, err)
	}
	// The answer may be lost, so a repeat prints the line again.
	_, retired, _ := strings.Cut(lines[1], "forever: ")
	if again, err := rotateSigningKey(t.Context(), w.config, next); err != nil || !strings.Contains(again[0], "already") || !slices.Equal(again[1:], lines[1:]) {
		t.Errorf("a repeat: %q %v", again, err)
	}
	lines, err = rotateSigningKey(t.Context(), w.config, filepath.Join(newKeys(t), fileSigningKey))
	w.refused("a third key", "neither the configured nor the new key", lines, err)
	// A repeat believes only an event that the configured key signed.
	first := filepath.Join(w.config.SecretsDir, fileSigningKey)
	write(t, first, content(t, filepath.Join(newKeys(t), fileSigningKey)))
	lines, err = rotateSigningKey(t.Context(), w.config, next)
	w.refused("a repeat with another old key", "signed no event that gave the ledger to it", lines, err)
	w.put(oldSet, fileSigningKey)
	w.rewrite(`UPDATE aegis.events SET tag = set_byte(tag, 0, get_byte(tag, 0) # 1) WHERE kind = 'audit.key_rotated'`)
	lines, err = rotateSigningKey(t.Context(), w.config, next)
	w.refused("a repeat with a changed event", "signed no event that gave the ledger to it", lines, err)
	w.rewrite(`UPDATE aegis.events SET tag = set_byte(tag, 0, get_byte(tag, 0) # 1) WHERE kind = 'audit.key_rotated'`)
	if n := w.kinds("audit.key_rotated"); n != 1 {
		t.Errorf("%d rotations", n)
	}
	if _, err := build(t.Context(), w.config, w.app.log); err == nil || !strings.Contains(err.Error(), "signing key does not match") {
		t.Errorf("a start with the old key: %v", err)
	}

	w.put(newSet, fileSigningKey, fileVerifyKey)
	w.start()
	w.listen()
	w.otto = w.as("lab-operator")
	shown := func() any {
		detail := w.otto.do("GET", "/api/v1/calls/"+old.json["call_id"].(string), "")
		return detail.json["verification"].(map[string]any)["status"]
	}
	// Without the new public key nothing is confirmed and nothing is a mismatch.
	if report, _ := w.with(oldKey); report.Status != evidence.Incomplete {
		t.Errorf("with the old key only: %+v", report)
	}
	want(t, w.call(getBody), 503, "awaiting_checkpoint")
	if report, err := w.with(oldKey, newKey); err != nil || report.Status != evidence.Verified {
		t.Fatalf("with both keys: %+v %v", report, err)
	}
	want(t, w.call(getBody), 200, "completed")
	if got := shown(); got != "partial" {
		t.Errorf("without the retired key an old call is %v", got)
	}
	key, last, _ := strings.Cut(retired, " ")
	if last != strconv.Itoa(w.count(`SELECT max(seq) FROM aegis.events WHERE kind = 'audit.key_rotated'`)) || key != content(t, oldKey) {
		t.Errorf("the line for the retired key is %q", retired)
	}
	file := filepath.Join(w.config.SecretsDir, fileRetiredKeys)
	// The old key is worth nothing after the event that replaced it.
	for line, status := range map[string]string{key + " 3": "mismatch", retired: "verified"} {
		write(t, file, line)
		w.start()
		w.listen()
		if report, err := w.with(oldKey, newKey); err != nil || report.Status != evidence.Verified {
			t.Fatalf("after the next start: %+v %v", report, err)
		}
		if got := shown(); got != status {
			t.Errorf("with %q an old call is %v", line, got)
		}
	}
	for line, want := range map[string]string{key: "must be a public key and the number", key + " x": "must be a public key and the number", "zz 5": "must be a public key and the number",
		retired + "\n" + retired: "its own last event", retired + "\n" + key + " 4": "listed twice", content(t, newKey) + " 5": "is the key in use", key + " 0": "its own last event"} {
		write(t, file, line)
		if _, err := w.config.auditKeys(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", line, err)
		}
	}
	write(t, file, retired)
	if created, err := seed(t.Context(), w.config); err != nil || created {
		t.Errorf("the next bootstrap: %v %v", created, err)
	}

	// A backup from before the rotation continues only through the same key.
	use := func(set, line string) {
		t.Helper()
		w.put(set, fileSigningKey, fileVerifyKey)
		write(t, file, line)
	}
	use(oldSet, retired)
	if _, err := w.config.auditKeys(); err == nil {
		t.Error("the key in use may stay in the list of retired keys")
	}
	use(oldSet, "")
	restore()
	w.app.close()
	use(newSet, retired)
	lines, err = recoverCopy(t.Context(), w.config, recovery{head: w.head})
	w.refused("the new key on an old copy", "repeat each rotation to the same new key", lines, err)
	use(oldSet, "")
	accept := func(code string) (evidence.Report, error) {
		t.Helper()
		v := w.verifier(false)
		if v.trusted, err = loadPublicKeys([]string{oldKey, newKey}); err != nil {
			t.Fatal(err)
		}
		return v.accept(t.Context(), code)
	}
	code := w.recovered(w.head)
	w.start()
	w.listen()
	if report, _ := accept(code); report.Status != evidence.Mismatch {
		t.Errorf("the replaced key vouched for a restore: %+v", report)
	}
	w.app.close()
	if lines, err = rotateSigningKey(t.Context(), w.config, next); err != nil {
		t.Fatalf("%q %v", lines, err)
	}
	_, retired, _ = strings.Cut(lines[1], "forever: ")
	// Each key counts only at its place, also for the recovery that comes next.
	key, last, _ = strings.Cut(retired, " ")
	through, err := strconv.Atoi(last)
	if err != nil {
		t.Fatal(err)
	}
	for moved, want := range map[int]string{through - 1: "not in use at this place", through + 1: "a retired key signs event"} {
		use(newSet, key+" "+strconv.Itoa(moved))
		lines, err = recoverCopy(t.Context(), w.config, recovery{head: w.head})
		w.refused("a retired key at another place", want, lines, err)
	}
	use(newSet, retired)
	code = w.recovered(w.head)
	w.start()
	w.listen()
	if report, err := accept(code); err != nil || report.Status != evidence.Verified {
		t.Errorf("accept: %+v %v", report, err)
	}
	if err := unfreeze(t.Context(), w.config); err != nil {
		t.Error(err)
	}
}

// M2.7: each audit key has one period, so no key comes back. Otherwise no list
// of retired keys would fit the ledger any more.
func TestReplacedKeyStaysRetired(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	w.app.close()
	first := t.TempDir()
	for _, name := range []string{fileSigningKey, fileVerifyKey} {
		write(t, filepath.Join(first, name), w.secret(name))
	}
	second, third := newKeys(t), newKeys(t)
	retired := ""
	for _, set := range []string{second, third} {
		lines, err := rotateSigningKey(t.Context(), w.config, filepath.Join(set, fileSigningKey))
		if err != nil {
			t.Fatal(err)
		}
		_, line, _ := strings.Cut(lines[1], "forever: ")
		retired += line + "\n"
		write(t, filepath.Join(w.config.SecretsDir, fileRetiredKeys), strings.TrimSpace(retired))
		w.put(set, fileSigningKey, fileVerifyKey)
		for _, back := range []string{first, second}[:strings.Count(retired, "\n")] {
			if back == set {
				continue
			}
			lines, err = rotateSigningKey(t.Context(), w.config, filepath.Join(back, fileSigningKey))
			w.refused("an earlier key", "never comes back", lines, err)
		}
	}
	if n := w.kinds("audit.key_rotated"); n != 2 {
		t.Errorf("%d rotations", n)
	}
	w.start()
	w.listen()
	if report, err := w.with(filepath.Join(first, fileVerifyKey), filepath.Join(second, fileVerifyKey), filepath.Join(third, fileVerifyKey)); err != nil || report.Status != evidence.Verified {
		t.Errorf("%+v %v", report, err)
	}
}

// M2.7: a new action binding key ends open reviews and keeps every answer to a
// repeated request from turning into a second write.
func TestRotateBindingKey(t *testing.T) {
	c := newReviewed(t)
	done, open := c.ask(closing("INC-1042", 7)), c.ask(closing("INC-1043", 3))
	c.approve(done)
	want(t, c.resume(done, closing("INC-1042", 7)), 200, "completed")
	c.approve(open)
	set := newKeys(t)
	next := filepath.Join(set, fileBindingKey)

	lines, err := rotateBindingKey(t.Context(), c.config, next)
	c.refused("with a gateway", "stop every gateway", lines, err)
	c.app.close()
	lines, err = rotateBindingKey(t.Context(), c.config, filepath.Join(set, fileOwnerPassword))
	c.refused("a password", "must be in a file named action_binding.key", lines, err)
	if lines, err = rotateBindingKey(t.Context(), c.config, next); err != nil || !strings.HasPrefix(lines[1], "1 open reviews ended") {
		t.Fatalf("%q %v", lines, err)
	}
	if lines, err = rotateBindingKey(t.Context(), c.config, next); err != nil || len(lines) != 3 || !strings.Contains(lines[0], "already") {
		t.Errorf("a repeat: %q %v", lines, err)
	}
	if n := c.count(`SELECT count(*) FROM aegis.events WHERE kind = 'approval.invalidated' AND payload -> 'safe_summary' ->> 'cause' = 'binding_changed'`); n != 1 || c.kinds("binding.key_rotated") != 1 {
		t.Errorf("%d reviews ended, %d rotations", n, c.kinds("binding.key_rotated"))
	}
	if _, err := build(t.Context(), c.config, c.app.log); err == nil || !strings.Contains(err.Error(), "binding key does not match") {
		t.Errorf("a start with the old key: %v", err)
	}
	changes := filepath.Join(set, "changes.json")
	write(t, changes, `{"people":[],"integrations":[]}`)
	if _, err := apply(t.Context(), c.config, changes); err == nil {
		t.Error("admin apply went on with the old key")
	}

	c.put(set, fileBindingKey)
	c.start()
	before := c.tickets.Stats().Requests
	want(t, c.call(closing("INC-1042", 7), done.key), 409, "idempotency_mismatch")
	want(t, c.resume(done, closing("INC-1042", 7)), 409, "idempotency_mismatch")
	want(t, c.resume(open, closing("INC-1043", 3)), 409, "idempotency_mismatch")
	if r := c.status(done.call); r.json["state"] != "succeeded" {
		t.Errorf("the finished write: %d %s", r.status, r.body)
	}
	if n := c.tickets.Stats().Requests - before; n != 0 {
		t.Errorf("%d requests for repeats", n)
	}
	again := c.ask(closing("INC-1043", 3))
	c.approve(again)
	want(t, c.resume(again, closing("INC-1043", 3)), 200, "completed")
	c.checkLedger()

	// A gateway that holds another key than the database decides nothing.
	c.rewrite(`UPDATE aegis.tenants SET binding_key_id = $1`, "0123456789abcdef")
	n := c.calls()
	want(t, c.call(getBody), 503, "storage_unavailable")
	if c.calls() != n {
		t.Error("a gateway with another key stored a call")
	}
}
