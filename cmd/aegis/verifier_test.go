package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/internal/evidence"
)

// fill adds denied calls, so that the ledger needs several ranges.
func (w *watched) fill(n int) {
	w.t.Helper()
	w.grant(w.otto, denyClose)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range n / 8 {
				w.call(closeBody)
			}
		})
	}
	wg.Wait()
	w.grant(w.otto, allowRead, reviewClose)
}

// traced records the requests of the job. An answer other than 0 replaces the
// one of Aegis.
func (w *watched) traced(answer func(request string) int) *[]string {
	trace, inner := &[]string{}, w.app.evidence
	w.app.evidence = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		line := "GET " + r.URL.Query().Get("after_seq")
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			line = "POST verified"
			if bytes.Contains(body, []byte(`"mismatch"`)) {
				line = "POST mismatch"
			}
		}
		*trace = append(*trace, line)
		if answer != nil {
			if status := answer(line); status != 0 {
				rw.WriteHeader(status)
				return
			}
		}
		inner.ServeHTTP(rw, r)
	})
	w.listen()
	return trace
}

// job is a newly started repeating job with the saved position.
func (w *watched) job(lines *[]string) *watch {
	return &watch{verifier: w.verifier(false), every: 20 * time.Millisecond, fullEvery: 24 * time.Hour, print: func(full bool, r evidence.Report, err error) {
		line := string(r.Status)
		if full {
			line = "whole " + line
		}
		if err != nil {
			line += " failed"
		}
		*lines = append(*lines, line)
	}}
}

func (w *watched) certified() bool {
	_, err := os.Stat(w.head + ".whole")
	return err == nil
}

func (w *watched) steps(job *watch, n int) {
	for range n {
		job.step(w.t.Context(), time.Now)
	}
}

// damage changes one confirmed event and returns the repair.
func (w *watched) damage(seq int) (repair func()) {
	w.t.Helper()
	w.exec(`CREATE TABLE public.kept AS SELECT * FROM aegis.events WHERE seq = $1`, seq)
	w.rewrite(`UPDATE aegis.events SET payload = jsonb_set(payload, '{reason}', '"changed"') WHERE seq = $1`, seq)
	return func() {
		w.t.Helper()
		w.rewrite(`UPDATE aegis.events e SET payload = k.payload FROM public.kept k WHERE e.seq = k.seq AND e.tenant_id = k.tenant_id`)
	}
}

// M1: with a saved position the first report reads the newer events only, and
// the whole ledger is still checked afterwards.
func TestFirstReport(t *testing.T) {
	w := newWatched(t)
	w.fill(1200)
	w.verified(true)
	from := w.count(`SELECT max(seq) FROM aegis.checkpoints`)
	w.call(getBody)
	w.start()
	trace := w.traced(nil)
	want(t, w.call(getBody), 503, "awaiting_checkpoint")
	var lines []string
	job := w.job(&lines)
	if _, err := job.recent(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if first := []string{"GET " + strconv.Itoa(from), "POST verified"}; !slices.Equal(*trace, first) {
		t.Errorf("before the first report: %v, want %v", *trace, first)
	}
	want(t, w.call(getBody), 200, "completed")
	w.steps(job, 3)
	if job.passed.IsZero() || !slices.Contains(*trace, "GET 0") || !slices.Contains(*trace, "GET 1000") || !slices.Contains(lines, "whole verified") {
		t.Errorf("the whole ledger was not read: %v %v", *trace, lines)
	}
}

// M1: old tampering freezes dispatch, and neither a restart of the job nor
// newer valid events end that. A repaired ledger does.
func TestOldTampering(t *testing.T) {
	w := newWatched(t)
	w.fill(1200)
	w.verified(true)
	repair := w.damage(700)
	w.start()
	w.listen()
	var lines []string
	w.steps(w.job(&lines), 3)
	if lines[0] != "verified" || !slices.Contains(lines, "whole mismatch") || w.certified() {
		t.Errorf("job %v, certificate %v", lines, w.certified())
	}
	want(t, w.call(getBody), 503, "dispatch_frozen")

	lines = nil
	w.steps(w.job(&lines), 2)
	if slices.ContainsFunc(lines, func(s string) bool { return strings.Contains(s, "verified") }) {
		t.Errorf("restarted job %v", lines)
	}
	if err := unfreeze(t.Context(), w.config); err == nil {
		t.Error("the freeze ended on a changed ledger")
	}

	repair()
	lines = nil
	job := w.job(&lines)
	w.steps(job, 1)
	if !slices.Equal(lines, []string{"whole verified"}) || w.certified() {
		t.Errorf("after the repair %v, certificate during the freeze %v", lines, w.certified())
	}
	if err := unfreeze(t.Context(), w.config); err != nil {
		t.Fatal(err)
	}
	want(t, w.call(getBody), 200, "completed")
	if w.steps(job, 1); !w.certified() {
		t.Error("no certificate after the freeze")
	}
}

// A mismatch report that Aegis did not take is sent again before anything else.
func TestLostMismatch(t *testing.T) {
	w := newWatched(t)
	w.fill(1200)
	w.verified(true)
	w.damage(700)
	w.start()
	lost := false
	trace := w.traced(func(request string) int {
		if request == "POST mismatch" && !lost {
			lost = true
			return http.StatusServiceUnavailable
		}
		return 0
	})
	var lines []string
	job := w.job(&lines)
	w.steps(job, 1)
	if !lost || w.certified() {
		t.Fatalf("job %v, certificate %v", lines, w.certified())
	}
	*trace = nil
	w.steps(job, 1)
	if len(*trace) == 0 || (*trace)[0] != "POST mismatch" {
		t.Errorf("next requests %v", *trace)
	}
	want(t, w.call(getBody), 503, "dispatch_frozen")
}

// A range that cannot be read withdraws the confirmation instead of hiding it.
func TestUnreadableRange(t *testing.T) {
	w := newWatched(t)
	w.fill(1200)
	w.verified(true)
	broken := true
	trace := w.traced(func(request string) int {
		if request == "GET 0" && broken {
			return http.StatusServiceUnavailable
		}
		return 0
	})
	var lines []string
	job := w.job(&lines)
	w.steps(job, 5)
	if n := strings.Count(strings.Join(*trace, ","), "POST verified"); n != 1 || lines[len(lines)-1] != "whole incomplete failed" || w.certified() {
		t.Errorf("%d reports, job %v, certificate %v", n, lines, w.certified())
	}
	// A new process cannot forget it.
	*trace = nil
	w.steps(w.job(&lines), 2)
	if slices.Contains(*trace, "POST verified") {
		t.Errorf("after a restart: %v", *trace)
	}
	broken = false
	w.steps(job, 4)
	if !w.certified() || lines[len(lines)-1] == "whole incomplete failed" {
		t.Errorf("after the fault: %v, certificate %v", lines, w.certified())
	}
}

// Without a valid certificate a new job reads everything before it reports.
func TestCertificate(t *testing.T) {
	w := newWatched(t)
	w.fill(1200)
	w.verified(true)
	path := w.head + ".whole"
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	head, err := os.ReadFile(w.head)
	if err != nil {
		t.Fatal(err)
	}
	trace := w.traced(nil)
	at := func(when time.Time) string {
		return `{"whole_at":"` + when.UTC().Format(time.RFC3339) + `",` + strings.SplitN(string(good), ",", 2)[1]
	}
	for name, c := range map[string]struct {
		content string
		whole   bool
	}{
		"valid":            {string(good), false},
		"recent":           {at(time.Now().Add(-47 * time.Hour)), false},
		"missing":          {"", true},
		"old":              {at(time.Now().Add(-49 * time.Hour)), true},
		"from the future":  {at(time.Now().Add(time.Hour)), true},
		"another position": {strings.Replace(string(good), `"seq":"1`, `"seq":"2`, 1), true},
		"another tag":      {strings.Replace(string(good), `"tag":"`, `"tag":"0`, 1), true},
		"unknown field":    {strings.Replace(string(good), "{", `{"x":1,`, 1), true},
		"not JSON":         {"yes", true},
	} {
		write(t, w.head, strings.TrimSpace(string(head)))
		write(t, path, c.content)
		if c.content == "" {
			_ = os.Remove(path)
		}
		*trace = nil
		var lines []string
		if _, err := w.job(&lines).recent(t.Context(), time.Now()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if whole := (*trace)[0] == "GET 0"; whole != c.whole || (*trace)[len(*trace)-1] != "POST verified" {
			t.Errorf("%s: %v", name, *trace)
		}
	}
}

// An earlier release of the job froze dispatch and left the certificate alone.
func TestUpgradeWhileFrozen(t *testing.T) {
	w := newWatched(t)
	w.fill(1200)
	w.verified(true)
	w.damage(700)
	head, _ := os.ReadFile(w.head)
	certificate, _ := os.ReadFile(w.head + ".whole")
	if report, _ := w.check(false); report.Status != evidence.Mismatch {
		t.Fatalf("%+v", report)
	}
	for name, data := range map[string][]byte{w.head: head, w.head + ".whole": certificate} {
		write(t, name, strings.TrimSpace(string(data)))
	}
	var lines []string
	if report, _ := w.job(&lines).recent(t.Context(), time.Now()); report.Status != evidence.Mismatch {
		t.Errorf("first report %+v", report)
	}
	if err := unfreeze(t.Context(), w.config); err == nil {
		t.Error("the freeze ended on a changed ledger")
	}
}

// Without --every the job reports first and its exit code covers everything.
func TestSingleCheck(t *testing.T) {
	w := newWatched(t)
	w.fill(1200)
	w.verified(true)
	trace := w.traced(nil)
	var lines []string
	if err := w.job(&lines).once(t.Context()); err != nil || (*trace)[1] != "POST verified" || !slices.Contains(*trace, "GET 0") {
		t.Errorf("%v %v %v", err, *trace, lines)
	}
	w.damage(700)
	err := w.job(&lines).once(t.Context())
	if exit, ok := errors.AsType[*exitError](err); !ok || exit.code != evidence.Mismatch.ExitCode() {
		t.Errorf("a changed ledger: %v %v", err, lines)
	}
	want(t, w.call(getBody), 503, "dispatch_frozen")
}

// A full check in every report needs no second one in the background.
func TestAlwaysFull(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	trace := w.traced(nil)
	var lines []string
	job := w.job(&lines)
	job.fullEvery = 0
	for range 4 {
		*trace = nil
		if pause := job.step(t.Context(), time.Now); pause != job.every || !slices.Equal(*trace, []string{"GET 0", "POST verified"}) {
			t.Errorf("pause %s, requests %v", pause, *trace)
		}
	}
}

func (l *lab) pg(args ...string) {
	l.t.Helper()
	list, err := exec.CommandContext(l.t.Context(), "docker", "ps", "--filter", "label=aegis.test=1", "--format", "{{.ID}} {{.Ports}}").Output()
	if err != nil {
		l.t.Fatal(err)
	}
	id := ""
	for line := range strings.Lines(string(list)) {
		if strings.Contains(line, ":"+strconv.Itoa(l.db.Port())+"->") {
			id = strings.Fields(line)[0]
		}
	}
	if out, err := exec.CommandContext(l.t.Context(), "docker", append([]string{"exec", id}, args...)...).CombinedOutput(); err != nil {
		l.t.Fatalf("%v: %v %s", args, err, out)
	}
}

// M1: a real dump is restored under a running gateway. The agent was disabled
// and the approval was used after the dump.
func TestRestoreUnderGateway(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	p := w.ask(closeBody)
	w.approve(p)
	file := "/tmp/" + w.db.Name + ".dump"
	w.pg("pg_dump", "-U", "postgres", "-Fc", "-f", file, w.db.Name)
	want(t, w.resume(p, closeBody), 200, "completed")
	path := "/api/v1/agents/" + w.agentID("triage-bot")
	tag := w.otto.do("GET", path, "").json["etag"].(string)
	if r := w.otto.do("PATCH", path, `{"status":"disabled"}`, header("If-Match", `"`+tag+`"`)); r.status != 200 {
		t.Fatalf("disable: %d %s", r.status, r.body)
	}
	want(t, w.call(getBody), 403, "agent_inactive")
	w.verified(false)
	before := w.tickets.Stats().Requests

	restored := w.db.Name + "_restored"
	w.pg("createdb", "-U", "postgres", "-T", "template0", "-O", "aegis_owner", restored)
	w.pg("pg_restore", "-U", "postgres", "-d", restored, file)
	// Use both pools now. A pool checks a connection only after a second without
	// use, so the quick swap leaves it with cut connections that it still trusts.
	w.as("lab-operator")
	want(t, w.call(getBody), 403, "agent_inactive")
	w.pg("psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-c", "DROP DATABASE "+w.db.Name+" WITH (FORCE)", "-c", "ALTER DATABASE "+restored+" RENAME TO "+w.db.Name)
	// Each cut connection may refuse one request as unavailable. More refusals or
	// any other answer is a fault.
	refused := 0
	// Sign-ins write first, so the restored ledger grows past the old end.
	for signedIn := 0; signedIn < 40; {
		location, cookie := w.begin()
		callback, err := w.issuer.SignIn(location, "lab-operator")
		if err != nil {
			t.Fatal(err)
		}
		switch to := w.finish(callback, cookie).header.Get("Location"); {
		case to == "/":
			signedIn++
		case to == "/?signin_error=unavailable" && refused < manageConns:
			refused++
		default:
			t.Fatalf("sign-in after %d good ones and %d refusals: %s", signedIn, refused, to)
		}
	}
	cut := enforceConns
	closed := func(ask func() reply) {
		t.Helper()
		r := ask()
		for ; r.json["reason"] == "storage_unavailable" && cut > 0; cut-- {
			r = ask()
		}
		want(t, r, 503, "awaiting_checkpoint")
	}
	closed(func() reply { return w.call(getBody) })
	closed(func() reply { return w.resume(p, closeBody) })
	w.start()
	w.listen()
	want(t, w.call(getBody), 503, "awaiting_checkpoint")
	var lines []string
	if report, _ := w.job(&lines).recent(t.Context(), time.Now()); report.Status != evidence.Mismatch {
		t.Errorf("the restore was not found: %+v", report)
	}
	want(t, w.call(getBody), 503, "dispatch_frozen")
	want(t, w.resume(p, closeBody), 503, "dispatch_frozen")
	if n := w.tickets.Stats().Requests - before; n != 0 {
		t.Errorf("%d requests on authority from before the restore", n)
	}
}

// A vote from before a restart is not used, because a restored copy cannot tell
// whether it was used already. A closed gate leaves it alone.
func TestVoteBeforeRestart(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	p := w.ask(closeBody)
	w.approve(p)
	w.start()
	w.listen()
	want(t, w.resume(p, closeBody), 503, "awaiting_checkpoint")
	if got := w.history(p.call); strings.Contains(got, "invalidated") {
		t.Errorf("history %s", got)
	}
	w.verified(false)
	want(t, w.resume(p, closeBody), 409, "approval_invalidated")
	if n := w.tickets.Stats().Closes; n != 0 {
		t.Errorf("%d closes", n)
	}
	q := w.ask(closeBody)
	w.approve(q)
	want(t, w.resume(q, closeBody), 200, "completed")
	w.checkLedger()
}

// A stop of the job, or an outage of Aegis, during the check of the whole
// ledger says nothing about the ledger. The next start is as fast as before.
func TestInterruptedCheck(t *testing.T) {
	for name, outage := range map[string]bool{"the job is stopped": false, "Aegis is down": true} {
		t.Run(name, func(t *testing.T) {
			w := newWatched(t)
			w.fill(1200)
			w.verified(true)
			from := w.count(`SELECT max(seq) FROM aegis.checkpoints`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			down := false
			trace := w.traced(func(request string) int {
				if request == "GET 0" {
					down = outage
					if !outage {
						cancel()
					}
				}
				if down {
					return http.StatusServiceUnavailable
				}
				return 0
			})
			var lines []string
			job := w.job(&lines)
			for range 3 {
				job.step(ctx, time.Now)
			}
			if !slices.Contains(*trace, "GET 0") || !w.certified() {
				t.Fatalf("requests %v, job %v, certificate %v", *trace, lines, w.certified())
			}
			if n := strings.Count(strings.Join(*trace, ","), "POST verified"); n != 1 {
				t.Errorf("%d reports while a range could not be read", n)
			}
			down, *trace = false, nil
			if _, err := w.job(&lines).recent(t.Context(), time.Now()); err != nil || (*trace)[0] == "GET 0" {
				t.Errorf("after the restart: %v %v, saved position near %d", *trace, err, from)
			}
		})
	}
}

// A first run without a position also sees that dispatch is frozen.
func TestFirstRunWhileFrozen(t *testing.T) {
	w := newWatched(t)
	w.verified(true)
	repair := w.damage(3)
	if report, _ := w.check(true); report.Status != evidence.Mismatch {
		t.Fatalf("%+v", report)
	}
	repair()
	if err := os.Remove(w.head); err != nil {
		t.Fatal(err)
	}
	if report, err := w.verifier(true).run(t.Context(), false); err != nil || report.Status != evidence.Verified {
		t.Fatalf("%+v %v", report, err)
	}
	if w.certified() {
		t.Error("a certificate exists during a freeze")
	}
}
