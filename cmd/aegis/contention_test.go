package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
	<-released
}
