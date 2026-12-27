package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/evidence"
)

// dump saves the database and returns a function that puts the copy in place of
// the present database, as an operator does while Aegis is stopped.
func (w *watched) dump(name string) (restore func()) {
	w.t.Helper()
	file := "/tmp/" + w.db.Name + "_" + name + ".dump"
	w.pg("pg_dump", "-U", "postgres", "-Fc", "-f", file, w.db.Name)
	return func() {
		w.t.Helper()
		w.pg("dropdb", "-U", "postgres", "--force", w.db.Name)
		w.pg("createdb", "-U", "postgres", "-T", "template0", "-O", "aegis_owner", w.db.Name)
		w.pg("pg_restore", "-U", "postgres", "--single-transaction", "--exit-on-error", "-d", w.db.Name, file)
		w.start()
		w.listen()
	}
}

// recovered runs the command as an operator does: look first, then confirm.
// It returns the code for the verifier.
func (w *watched) recovered(head string) (code string) {
	w.t.Helper()
	in := recovery{head: head, without: head == ""}
	end := w.count(`SELECT max(seq) FROM aegis.events`)
	look, err := recoverCopy(w.t.Context(), w.config, in)
	if err != nil {
		w.t.Fatal(err)
	}
	if n := w.count(`SELECT max(seq) FROM aegis.events`); n != end || !strings.Contains(look[len(look)-1], fmt.Sprintf("--confirm %d", end)) {
		w.t.Errorf("the look added %d events and says %q", n-end, look)
	}
	in.confirm = int64(end)
	done, err := recoverCopy(w.t.Context(), w.config, in)
	if err != nil {
		w.t.Fatal(err)
	}
	if would, did := strings.TrimPrefix(look[2], "this would happen: "), strings.TrimPrefix(done[2], "done: "); would != did {
		w.t.Errorf("shown %q, done %q", would, did)
	}
	_, code, _ = strings.Cut(done[len(done)-1], "--accept-recovery ")
	code, _, _ = strings.Cut(code, ",")
	return code
}

func (w *watched) saved() string {
	w.t.Helper()
	data, err := os.ReadFile(w.head)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

// M2.7: everything that was revoked, used or withdrawn after the backup stays
// dead, whether the verifier can see the loss or not.
func TestRecovery(t *testing.T) {
	for name, noticed := range map[string]bool{"the loss is noticed": true, "the backup is newer than the saved position": false} {
		t.Run(name, func(t *testing.T) {
			w := newWatched(t, func(c *Config) {
				c.MCP = &MCPConfig{Resource: mcpURL, Integration: "lab-tickets", Issuer: c.OIDC.Issuer, Algorithms: []string{"ES256"}, Origins: []string{pageOrigin}}
			})
			client := &protocol{connected: w.connected, otto: w.otto}
			client.bind("triage-bot", "active")
			client.settle()
			access := client.token()
			w.verified(true)
			if r := client.read(access); at(r, "result", "structuredContent", "status") != "open" {
				t.Fatalf("read over MCP: %d %s", r.status, r.body)
			}
			used, rejected := w.ask(closing("INC-1042", 7)), w.ask(closing("INC-1043", 3))
			w.approve(used)
			ana := w.as("lab-analyst")
			restore := w.dump("before")

			// All of this is lost.
			want(t, w.resume(used, closing("INC-1042", 7)), 200, "completed")
			if r := w.rita.vote(rejected.approval, "1", "reject", "not_needed"); r.status != 200 {
				t.Fatalf("reject: %d %s", r.status, r.body)
			}
			w.apply(w.person("ana", "Ana Analyst", "lab-analyst", "disabled", `"analyst"`))
			client.bind("triage-bot", "revoked")
			path := "/api/v1/agents/" + w.agentID("triage-bot")
			tag := func(r reply) string { return `"` + r.json["etag"].(string) + `"` }
			if r := w.otto.do("POST", path+"/rotate", `{}`, header("If-Match", tag(w.otto.do("GET", path, "")))); r.status != 200 {
				t.Fatalf("rotate: %d %s", r.status, r.body)
			}
			if r := w.otto.do("PATCH", path, `{"status":"disabled"}`, header("If-Match", tag(w.otto.do("GET", path, "")))); r.status != 200 {
				t.Fatalf("disable: %d %s", r.status, r.body)
			}
			if r := w.grant(w.otto, "triage-bot incident.get deny"); r.status != 201 {
				t.Fatalf("withdraw: %d %s", r.status, r.body)
			}
			if noticed {
				w.verified(false)
			}
			before, sent := w.saved(), w.tickets.Stats().Requests
			position, err := loadHead(w.head)
			if err != nil {
				t.Fatal(err)
			}

			restore()
			if noticed {
				if report, _ := w.check(false); report.Status != evidence.Mismatch {
					t.Fatalf("the loss was not noticed: %+v", report)
				}
			}
			code := w.recovered(w.head)
			dead := func(when string) {
				t.Helper()
				for name, r := range map[string]reply{"the used grant": w.resume(used, closing("INC-1042", 7)), "the rejected review": w.resume(rejected, closing("INC-1043", 3)),
					"the replaced token": w.call(getBody)} {
					if r.status < 400 {
						t.Errorf("%s: %s works: %d %s", when, name, r.status, r.body)
					}
				}
				if r := client.read(access); r.status != 401 {
					t.Errorf("%s: the revoked client works: %d %s", when, r.status, r.body)
				}
				for name, b := range map[string]*browser{"ana": ana, "otto": w.otto, "rita": w.rita} {
					if r := b.do("GET", "/api/v1/me", ""); r.status != 401 {
						t.Errorf("%s: the session of %s works: %d", when, name, r.status)
					}
				}
				if n := w.tickets.Stats().Requests - sent; n != 0 {
					t.Errorf("%s: %d requests on lost authority", when, n)
				}
			}
			dead("after the recovery")
			if err := unfreeze(t.Context(), w.config); err == nil {
				t.Error("dispatch opened before the verifier accepted")
			}
			if _, err := w.verifier(false).accept(t.Context(), strings.Repeat("0", 32)); err == nil && !noticed || w.saved() != before {
				t.Error("a wrong code moved the saved position")
			}
			if report, _ := w.check(false); noticed && report.Status != evidence.Mismatch {
				t.Errorf("a normal run accepted the restored ledger: %+v", report)
			}
			for range 2 { // The second run repeats an interrupted one.
				if report, err := w.verifier(false).accept(t.Context(), code); err != nil || report.Status != evidence.Verified {
					t.Fatalf("accept: %+v %v", report, err)
				}
			}
			if lost, _ := os.ReadFile(w.head + ".lost-" + position.Seq); noticed && string(lost) != before {
				t.Errorf("the lost position is not kept: %q", lost)
			}
			if err := unfreeze(t.Context(), w.config); err != nil {
				t.Fatal(err)
			}
			w.verified(false)
			dead("after dispatch opened")

			// New authority comes only from the file of the operator.
			file := fmt.Sprintf(`{"people":`+people+`,"integrations":`+ticketsIntegration+`}`, w.config.OIDC.Issuer)
			w.apply(strings.Replace(file, `"subject":"lab-analyst","status":"active"`, `"subject":"lab-analyst","status":"disabled"`, 1))
			dead("after admin apply")
			w.otto, w.rita = w.as("lab-operator"), w.as("lab-reviewer")
			if r := w.otto.do("PATCH", path, `{"status":"active"}`, header("If-Match", tag(w.otto.do("GET", path, "")))); r.status != 200 {
				t.Fatalf("enable: %d %s", r.status, r.body)
			}
			want(t, w.call(getBody), 401, "unauthenticated")
			r := w.otto.do("POST", path+"/rotate", `{}`, header("If-Match", tag(w.otto.do("GET", path, ""))))
			token := header("Authorization", "Bearer "+fmt.Sprint(r.json["token"]))
			want(t, w.call(getBody, token), 403, "no_grant")
			if r := w.grant(w.otto, allowRead, reviewClose); r.status != 201 {
				t.Fatalf("publish: %d %s", r.status, r.body)
			}
			want(t, w.resume(used, closing("INC-1042", 7), token), 409, "approval_invalidated")
			want(t, w.resume(rejected, closing("INC-1043", 3), token), 409, "approval_invalidated")
			if n := w.tickets.Stats().Requests - sent; n != 0 {
				t.Errorf("%d requests on lost authority", n)
			}
			want(t, w.call(getBody, token), 200, "completed")
			if r := client.read(client.token()); r.status != 401 {
				t.Errorf("the client works without a new binding: %d", r.status)
			}
			w.verified(false)

			// The same backup again is a new loss, and the old code is worth nothing.
			after := w.saved()
			restore()
			if report, _ := w.verifier(false).accept(t.Context(), code); report.Status != evidence.Mismatch || w.saved() != after {
				t.Errorf("a second restore was accepted: %+v", report)
			}
			want(t, w.call(getBody), 503, "dispatch_frozen")
		})
	}
}

// A recovery starts only on an intact copy, for the right position and with
// the right keys. A refusal changes nothing.
func TestRecoveryIsRefused(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	end := int64(w.count(`SELECT max(seq) FROM aegis.events`))
	good := w.saved()
	refuse := func(name, want string, c Config, in recovery) {
		t.Helper()
		n := w.count(`SELECT max(seq) FROM aegis.events`)
		if lines, err := recoverCopy(t.Context(), c, in); err == nil || !strings.Contains(err.Error(), want) || len(lines) != 0 {
			t.Errorf("%s: %q %v", name, lines, err)
		}
		if w.count(`SELECT max(seq) FROM aegis.events`) != n {
			t.Errorf("%s changed the ledger", name)
		}
	}
	refuse("no position", "either --head or --without-head", w.config, recovery{confirm: end})
	refuse("both", "either --head or --without-head", w.config, recovery{head: w.head, without: true, confirm: end})
	refuse("another end", fmt.Sprintf("ends at event %d and not %d", end, end-1), w.config, recovery{head: w.head, confirm: end - 1})
	alone := w.config
	alone.CheckpointsRequired = false
	refuse("no verifier", "needs the independent verifier", alone, recovery{head: w.head, confirm: end})
	foreign := w.dir + "/foreign.json"
	write(t, foreign, strings.Replace(strings.TrimSpace(good), w.config.TenantID.String(), "0b8f2a56-6c1d-4a51-8b0a-3f1f5c2d9e70", 1))
	refuse("another tenant", "another tenant", w.config, recovery{head: foreign, confirm: end})
	other := w.config
	other.SecretsDir = t.TempDir()
	for _, name := range []string{fileOwnerPassword, fileExportPassword, fileBindingKey} {
		write(t, other.SecretsDir+"/"+name, w.secret(name))
	}
	write(t, other.SecretsDir+"/"+fileSigningKey, strings.Repeat("ab", 32))
	refuse("another signing key", "not trusted", other, recovery{head: w.head, confirm: end})

	repair := w.damage(3)
	refuse("a damaged event", "not intact at event 3", w.config, recovery{head: w.head, confirm: end})
	refuse("a damaged event without a position", "not intact at event 3", w.config, recovery{without: true, confirm: end})
	repair()
	w.rewrite(`UPDATE aegis.audit_heads SET seq = seq - 1, tag = (SELECT tag FROM aegis.events WHERE seq = $1)`, end-1)
	refuse("a hidden event", "promises events through", w.config, recovery{head: w.head, confirm: end - 1})
	w.rewrite(`UPDATE aegis.audit_heads SET seq = $1, tag = (SELECT tag FROM aegis.events WHERE seq = $1)`, end)

	// The verifier refuses a recovery that was made for another position.
	early := w.dir + "/early.json"
	write(t, early, strings.TrimSpace(good))
	w.as("lab-analyst")
	w.verified(false)
	restore := w.dump("late")
	w.as("lab-analyst")
	w.verified(false)
	restore()
	late := w.saved()
	code := w.recovered(early)
	if report, _ := w.verifier(false).accept(t.Context(), code); report.Status != evidence.Mismatch || !strings.Contains(report.Detail, "another position") || w.saved() != late {
		t.Errorf("a recovery for another position was accepted: %+v", report)
	}
	code = w.recovered(w.head)
	if report, err := w.verifier(false).accept(t.Context(), code); err != nil || report.Status != evidence.Verified {
		t.Errorf("accept: %+v %v", report, err)
	}
}

// Without the saved position the verifier starts anew. The command says that
// nobody can tell what is lost.
func TestRecoveryWithoutPosition(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	if err := os.Remove(w.head); err != nil {
		t.Fatal(err)
	}
	end := int64(w.count(`SELECT max(seq) FROM aegis.events`))
	lines, err := recoverCopy(t.Context(), w.config, recovery{without: true, confirm: end})
	if err != nil || !strings.Contains(strings.Join(lines, "\n"), "nobody can tell how many events are lost") || !strings.Contains(lines[len(lines)-1], "--first") {
		t.Fatalf("%q %v", lines, err)
	}
	w.verified(true)
	if err := unfreeze(t.Context(), w.config); err != nil {
		t.Error(err)
	}
}

// The answer to the commit is lost. A repeat is safe, and the newest code
// counts.
func TestRecoveryLostCommit(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	// An outage while the copy is read says nothing about the copy.
	broken := newCutter(t, w.db.Port())
	broken.user = roleExport
	gone := broken.cut(func(s *severed) { s.hangUp() })
	unread := w.config
	unread.Database.Port = broken.port
	if _, _, err := unread.intact(t.Context(), nil); err == nil || strings.Contains(err.Error(), "not intact") {
		t.Errorf("an unreadable copy: %v", err)
	}
	<-gone

	c := newCutter(t, w.db.Port())
	c.user = roleOwner
	direct := w.config.Database
	w.config.Database.Port = c.port
	end := int64(w.count(`SELECT max(seq) FROM aegis.events`))
	done := c.cut(lost)
	if lines, err := recoverCopy(t.Context(), w.config, recovery{head: w.head, confirm: end}); err == nil || !strings.Contains(err.Error(), "repeat") || len(lines) != 0 {
		t.Errorf("%q %v", lines, err)
	}
	<-done
	w.config.Database = direct
	if n := w.kinds("ledger.recovered"); n != 1 {
		t.Fatalf("%d recoveries", n)
	}
	code := w.recovered(w.head)
	if report, err := w.verifier(false).accept(t.Context(), code); err != nil || report.Status != evidence.Verified {
		t.Errorf("accept: %+v %v", report, err)
	}
	if n := w.kinds("ledger.recovered"); n != 2 {
		t.Errorf("%d recoveries", n)
	}
}

// M2.7: a report in the copy can carry a time that has not come yet, because
// the clock of the lost server was ahead.
func TestRecoveryWithReportFromTheFuture(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	w.rewrite(`UPDATE aegis.checkpoints SET reported_at = clock_timestamp() + interval '1 hour'`)
	code := w.recovered(w.head)
	if err := unfreeze(t.Context(), w.config); err == nil {
		t.Error("the report of the copy opened dispatch")
	}
	if report, err := w.verifier(false).accept(t.Context(), code); err != nil || report.Status != evidence.Verified {
		t.Fatalf("accept: %+v %v", report, err)
	}
	if err := unfreeze(t.Context(), w.config); err != nil {
		t.Error(err)
	}
	w.start()
	w.listen()
	w.verified(false)
	if n := w.count(`SELECT count(*) FROM aegis.checkpoints WHERE reported_at > clock_timestamp()`); n != 0 {
		t.Errorf("%d reports are from the future", n)
	}
}

// Two histories can lose a position with the same number.
func TestLostPositionsAreKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "head.json.lost-7")
	for _, text := range []string{"a", "b", "b", "c", "a"} {
		if err := keepLost(path, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if got := content(t, path) + content(t, path+"-2") + content(t, path+"-3"); got != "abc" {
		t.Errorf("kept %q", got)
	}
	if _, err := os.Stat(path + "-4"); err == nil {
		t.Error("the same position is kept twice")
	}
}
