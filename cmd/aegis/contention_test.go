package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
)

// A revocation, an offline change and a freeze get through although agents
// keep the configuration lock busy all the time.
func TestChangesUnderLoad(t *testing.T) {
	c := newReviewed(t)
	c.grant(c.otto, denyClose)
	stop := make(chan struct{})
	var group sync.WaitGroup
	var answered atomic.Int64
	for range 12 {
		group.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					c.call(closeBody)
					answered.Add(1)
				}
			}
		})
	}
	defer func() { close(stop); group.Wait() }()
	for deadline := time.Now().Add(5 * time.Second); answered.Load() < 50; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the load did not start")
		}
	}
	path, status := "/api/v1/agents/"+c.agentID("triage-bot"), []string{"disabled", "active"}
	for i := range 6 {
		tag := c.otto.do("GET", path, "").json["etag"].(string)
		if r := c.otto.do("PATCH", path, `{"status":"`+status[i%2]+`"}`, header("If-Match", `"`+tag+`"`)); r.status != 200 {
			t.Errorf("change %d: %d %s", i, r.status, r.body)
		}
	}
	c.apply(c.person("ana", "Ana A. Analyst", "lab-analyst", "active", `"analyst"`))
	if !c.freeze(t, nil) {
		t.Error("dispatch was not frozen")
	}
}

// freeze reports a mismatch with the time limit of the management role.
// waiting is closed as soon as the statement runs.
func (l *lab) freeze(t *testing.T, waiting chan<- struct{}) (changed bool) {
	t.Helper()
	ctx := context.Background()
	tx, err := l.db.As(t, "manage").Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('aegis.tenant_id', $1, true), set_config('statement_timeout', '2000', true)`, l.config.TenantID.String()); err != nil {
		t.Fatal(err)
	}
	if waiting != nil {
		close(waiting)
	}
	if err := tx.QueryRow(ctx, `SELECT aegis.freeze_dispatch('ledger_mismatch')`).Scan(&changed); err != nil {
		t.Errorf("freeze: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Errorf("freeze: %v", err)
	}
	return changed
}

// A mismatch that arrives while the owner ends an earlier freeze wins.
func TestFreezeDuringUnfreeze(t *testing.T) {
	l := newLab(t)
	if !l.freeze(t, nil) || l.freeze(t, nil) {
		t.Fatal("the first freeze counts once")
	}
	ctx := context.Background()
	tx, err := l.db.As(t, "owner").Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{`SELECT set_config('aegis.tenant_id', '` + l.config.TenantID.String() + `', true)`, `SELECT pg_advisory_xact_lock(aegis.configuration_key())`,
		`UPDATE aegis.tenants SET frozen_at = NULL, frozen_reason = NULL`} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	waiting, frozen := make(chan struct{}), make(chan bool, 1)
	go func() { frozen <- l.freeze(t, waiting) }()
	<-waiting
	time.Sleep(200 * time.Millisecond)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if !<-frozen || l.count(`SELECT count(*) FROM aegis.tenants WHERE frozen_at IS NOT NULL`) != 1 {
		t.Error("the mismatch was lost")
	}
}

// A confirmed outcome survives a ledger that is busy for longer than an
// admission may take.
func TestOutcomeUnderContention(t *testing.T) {
	c := newReviewed(t, func(c *Config) { c.Limits.AdmissionDeadlineMS = 700 })
	p := c.ask(closeBody)
	c.approve(p)
	api := c.server.Config.Handler
	var once sync.Once
	released := make(chan struct{})
	c.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, r)
		once.Do(func() {
			ctx := context.Background()
			tx, err := c.db.Admin(t).Begin(ctx)
			if err == nil {
				_, err = tx.Exec(ctx, `SELECT 1 FROM aegis.audit_heads FOR UPDATE`)
			}
			if err != nil {
				t.Error(err)
			}
			time.AfterFunc(3*time.Second, func() { _ = tx.Rollback(ctx); close(released) })
		})
		for name, values := range rec.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
	if r := c.resume(p, closeBody); r.status != 200 || r.json["state"] != "succeeded" {
		t.Errorf("resume: %d %s", r.status, r.body)
	}
	if s := c.status(p.call); s.json["state"] != "succeeded" || c.tickets.Stats().Closes != 1 {
		t.Errorf("stored: %s, %d closes", s.body, c.tickets.Stats().Closes)
	}
	select {
	case <-released:
	case <-time.After(10 * time.Second):
		t.Error("the target was never asked")
	}
}

// overlap runs an offline change that waits for held locks, starts a request
// meanwhile and then lets both finish. It fails if the change does.
func (c *connected) overlap(held, changes string, request func() reply) reply {
	c.t.Helper()
	path := filepath.Join(c.t.TempDir(), "changes.json")
	write(c.t, path, changes)
	release := c.hold(held)
	changed, answered := make(chan error, 1), make(chan reply, 1)
	go func() { _, err := apply(context.Background(), c.config, path); changed <- err }()
	c.waiting(1)
	go func() { answered <- request() }()
	c.waiting(2)
	release()
	if err := <-changed; err != nil {
		c.t.Errorf("the change failed: %v", err)
	}
	return <-answered
}

// callback signs in at the provider and returns the last step at Aegis.
func (c *connected) callback(subject string, more ...*http.Cookie) func() reply {
	c.t.Helper()
	location, cookie := c.begin()
	back, err := c.issuer.SignIn(location, subject)
	if err != nil {
		c.t.Fatal(err)
	}
	u, err := url.Parse(back)
	if err != nil {
		c.t.Fatal(err)
	}
	return func() reply {
		return c.manage("GET", u.RequestURI(), "", func(r *http.Request) {
			for _, k := range append(more, cookie) {
				r.AddCookie(k)
			}
		})
	}
}

// live counts the usable sessions of a person.
func (l *lab) live(slug string) int {
	l.t.Helper()
	return l.count(`SELECT count(*) FROM aegis.sessions WHERE person_id = $1 AND revoked_at IS NULL`, l.personID(slug))
}

// A sign-in that overlaps a change of the same person ends as if it had come
// after the change.
func TestIdentityChangeDuringSignIn(t *testing.T) {
	const ledger = `SELECT 1 FROM aegis.audit_heads FOR UPDATE`
	for _, x := range []struct{ name, subject, status, roles, code string }{
		{"identity", "lab-stranger", "active", `"analyst"`, "no_membership"},
		{"disabled", "lab-analyst", "disabled", `"analyst"`, "no_membership"},
		{"no roles", "lab-analyst", "active", ``, "no_membership"},
		{"strong role", "lab-analyst", "active", `"reviewer"`, "mfa_required"},
	} {
		t.Run(x.name, func(t *testing.T) {
			c := newConnected(t)
			if err := c.issuer.SetAMR("lab-analyst", "pwd"); err != nil {
				t.Fatal(err)
			}
			r := c.overlap(ledger, c.person("ana", "Ana Analyst", x.subject, x.status, x.roles), c.callback("lab-analyst"))
			if to := r.header.Get("Location"); to != "/?signin_error="+x.code || cookies(r)["aegis_session"] != nil {
				t.Errorf("answer %d %s", r.status, to)
			}
			if n := c.live("ana"); n != 0 || c.kinds("session.opened") != 0 {
				t.Errorf("%d sessions, %d opened", n, c.kinds("session.opened"))
			}
		})
	}
	t.Run("reader token", func(t *testing.T) {
		c := newConnected(t)
		var slug, name string
		if err := c.db.Admin(t).QueryRow(t.Context(), `SELECT slug, display_name FROM aegis.people JOIN aegis.credentials c ON c.person_id = people.id`).Scan(&slug, &name); err != nil {
			t.Fatal(err)
		}
		changes := `{"people":[{"slug":"` + slug + `","display_name":"` + name + `","issuer":"","subject":"","status":"disabled","roles":["analyst"]}],"integrations":[]}`
		token := c.secret(fileReaderToken)
		want(t, c.overlap(ledger, changes, func() reply { return c.manage("POST", "/api/v1/session", `{"reader_token":"`+token+`"}`) }), 401, "unauthenticated")
		if n := c.live(slug); n != 0 {
			t.Errorf("%d sessions", n)
		}
	})
	// The change records Rita first and then reaches Ana. A request that locks
	// Ana's rows and then waits for the ledger would block it.
	people := func(c *connected) string {
		rita, ana := c.person("rita", "Rita R.", "lab-reviewer", "active", `"analyst"`), c.person("ana", "Ana Analyst", "lab-stranger", "active", `"analyst"`)
		return strings.Replace(rita, `],"integrations"`, `,`+strings.TrimPrefix(strings.TrimSuffix(ana, `],"integrations":[]}`), `{"people":[`)+`],"integrations"`, 1)
	}
	const memberships = `SELECT 1 FROM aegis.memberships m JOIN aegis.people p ON p.id = m.person_id WHERE p.slug = 'rita' FOR UPDATE OF m`
	t.Run("two people, sign-in", func(t *testing.T) {
		c := newConnected(t)
		if to := c.overlap(memberships, people(c), c.callback("lab-analyst")).header.Get("Location"); to != "/?signin_error=no_membership" || c.live("ana") != 0 {
			t.Errorf("answer %s, %d sessions", to, c.live("ana"))
		}
	})
	t.Run("two people, sign-in again", func(t *testing.T) {
		c := newConnected(t)
		again := c.callback("lab-analyst", c.as("lab-analyst").cookie)
		if to := c.overlap(memberships, people(c), again).header.Get("Location"); to != "/?signin_error=no_membership" || c.live("ana") != 0 {
			t.Errorf("answer %s, %d sessions", to, c.live("ana"))
		}
	})
	t.Run("two people, sign-out", func(t *testing.T) {
		c := newConnected(t)
		ana := c.as("lab-analyst")
		if r := c.overlap(memberships, people(c), func() reply { return ana.do("DELETE", "/api/v1/session", "") }); r.status != 204 || c.live("ana") != 0 {
			t.Errorf("answer %d %s, %d sessions", r.status, r.body, c.live("ana"))
		}
	})
}

// Someone whom the provider knows and Aegis does not is refused at once, even
// while a change of people runs. Waiting would take a connection from the people
// who are signed in.
func TestStrangerDuringChange(t *testing.T) {
	c := newConnected(t)
	last := c.callback("lab-stranger")
	defer c.hold(`SELECT pg_advisory_xact_lock(hashtextextended('aegis.configuration:` + c.config.TenantID.String() + `', 0))`)()
	r := last()
	if to := r.header.Get("Location"); to != "/?signin_error=no_membership" {
		t.Errorf("answer %d %s", r.status, to)
	}
}

// slow is a destination that blocks at first, like a pipe without a reader.
type slow struct {
	sync.Once
	written int
}

func (s *slow) Write(p []byte) (int, error) {
	s.Do(func() { time.Sleep(stallLimit + 2*time.Second) })
	s.written += len(p)
	return len(p), nil
}

// An export writes its file inside the transaction, so it has no such limit.
func TestSlowExport(t *testing.T) {
	c := newReviewed(t)
	for range 12 { // more than the export buffers
		want(t, c.call(getBody), 200, "completed")
	}
	var out slow
	if err := export(t.Context(), c.config, 0, 0, &out); err != nil || out.written == 0 {
		t.Errorf("%v after %d bytes", err, out.written)
	}
}

// A process that stalls inside a transaction keeps its locks. The database
// ends it after five seconds, so that decisions recover.
func TestStalledTransaction(t *testing.T) {
	type stall func(context.Context, ports.LedgerTx) error
	for _, x := range []struct {
		role, password string
		run            func(*postgres.DB, *reviewed, stall) error
	}{
		{roleEnforce, fileEnforcePassword, func(db *postgres.DB, _ *reviewed, hold stall) error {
			return postgres.EnforceStore{DB: db}.InTx(context.Background(), func(ctx context.Context, tx ports.EnforceTx) error { return hold(ctx, tx) })
		}},
		{roleManage, fileManagePassword, func(db *postgres.DB, _ *reviewed, hold stall) error {
			return postgres.ManageStore{DB: db}.InSessionTx(context.Background(), func(ctx context.Context, tx ports.SessionTx) error { return hold(ctx, tx) })
		}},
		{roleOwner, fileOwnerPassword, func(db *postgres.DB, c *reviewed, hold stall) error {
			key, err := c.config.key(fileBindingKey)
			if err != nil {
				return err
			}
			_, err = postgres.OwnerStore{DB: db}.Apply(context.Background(), postgres.Changes{BindingKeyID: evidence.KeyID(key), Identify: func(string, string) string { return "" },
				People: []postgres.PersonState{{Slug: "zoe", DisplayName: "Zoe", Active: true}}},
				func(ctx context.Context, tx ports.LedgerTx, _ model.Event) error { return hold(ctx, tx) })
			return err
		}},
	} {
		t.Run(x.role, func(t *testing.T) {
			c := newReviewed(t)
			db, err := c.config.open(t.Context(), x.role, x.password, 1, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			held, resumed, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			release := sync.OnceFunc(func() { close(resumed) })
			t.Cleanup(release)
			go func() {
				ended <- x.run(db, c, func(ctx context.Context, tx ports.LedgerTx) error {
					_, err := tx.LockHead(ctx)
					close(held)
					<-resumed
					return err
				})
			}()
			<-held
			begin := time.Now()
			want(t, c.call(getBody), 503, "storage_unavailable")
			r := c.call(getBody)
			for ; r.status != 200 && time.Since(begin) < 10*time.Second; r = c.call(getBody) {
				want(t, r, 503, "storage_unavailable")
			}
			if after := time.Since(begin); r.status != 200 || after > 8*time.Second {
				t.Errorf("after %s: %d %s", after, r.status, r.body)
			}
			release()
			if err := <-ended; err == nil {
				t.Error("the stalled transaction was committed")
			}
			c.checkLedger()
		})
	}
}
