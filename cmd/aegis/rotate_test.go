package main

import (
	"os"
	"path/filepath"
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
	if lines, err = rotateSigningKey(t.Context(), w.config, next); err != nil || !strings.HasPrefix(lines[0], "the audit key is now ") {
		t.Fatalf("%q %v", lines, err)
	}
	if lines, err = rotateSigningKey(t.Context(), w.config, next); err != nil || len(lines) != 1 || !strings.Contains(lines[0], "already") {
		t.Errorf("a repeat: %q %v", lines, err)
	}
	lines, err = rotateSigningKey(t.Context(), w.config, filepath.Join(newKeys(t), fileSigningKey))
	w.refused("a third key", "neither the configured nor the new key", lines, err)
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
	write(t, filepath.Join(w.config.SecretsDir, fileRetiredKeys), content(t, oldKey))
	w.start()
	w.listen()
	if report, err := w.with(oldKey, newKey); err != nil || report.Status != evidence.Verified {
		t.Fatalf("after the next start: %+v %v", report, err)
	}
	if got := shown(); got != "verified" {
		t.Errorf("with the retired key an old call is %v", got)
	}
	if created, err := seed(t.Context(), w.config); err != nil || created {
		t.Errorf("the next bootstrap: %v %v", created, err)
	}

	// A backup from before the rotation continues only through the same key.
	w.put(oldSet, fileSigningKey, fileVerifyKey)
	restore()
	w.app.close()
	w.put(newSet, fileSigningKey, fileVerifyKey)
	lines, err = recoverCopy(t.Context(), w.config, recovery{head: w.head})
	w.refused("the new key on an old copy", "repeat each rotation to the same new key", lines, err)
	w.put(oldSet, fileSigningKey, fileVerifyKey)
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
	w.put(newSet, fileSigningKey, fileVerifyKey)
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
	if lines, err = rotateBindingKey(t.Context(), c.config, next); err != nil || !strings.HasPrefix(lines[1], "1 open reviews ended") {
		t.Fatalf("%q %v", lines, err)
	}
	if lines, err = rotateBindingKey(t.Context(), c.config, next); err != nil || len(lines) != 1 || !strings.Contains(lines[0], "already") {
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
