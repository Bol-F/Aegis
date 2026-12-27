package main

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/migrations"
)

// known is the newest migration of this release.
func known() int {
	entries, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		panic(err)
	}
	return len(entries)
}

// future names the nth migration after this release.
func future(n int, name string) string { return fmt.Sprintf("%04d_%s.sql", known()+n, name) }

// later migrates as a later release with more files would.
func (l *lab) later(more map[string]string) error {
	l.t.Helper()
	files := fstest.MapFS{}
	entries, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		l.t.Fatal(err)
	}
	for _, e := range entries {
		data, err := fs.ReadFile(migrations.Files, e.Name())
		if err != nil {
			l.t.Fatal(err)
		}
		files[e.Name()] = &fstest.MapFile{Data: data}
	}
	for name, sql := range more {
		files[name] = &fstest.MapFile{Data: []byte(sql)}
	}
	all, err := postgres.LoadMigrations(files)
	if err != nil {
		l.t.Fatal(err)
	}
	signer, err := l.config.signer()
	if err != nil {
		l.t.Fatal(err)
	}
	db, err := l.config.open(context.Background(), roleOwner, fileOwnerPassword, 1, maintenanceTimeout)
	if err != nil {
		l.t.Fatal(err)
	}
	defer db.Close()
	writer := evidence.NewWriter(l.config.TenantID, signer)
	_, err = db.Migrate(context.Background(), all, func(ctx context.Context, tx ports.LedgerTx, m postgres.Migration) error {
		return writer.Append(ctx, tx, model.Event{ActorType: model.ActorOffline, Kind: model.KindMigrated,
			SafeSummary: map[string]any{"schema_version": m.Version, "checksum": m.Checksum}})
	})
	return err
}

const additive = "-- aegis:compatible-from 5\nCREATE TABLE aegis.later (a integer);"

// settled waits until the shared readiness result is new.
func (l *lab) settled() int {
	time.Sleep(1100 * time.Millisecond)
	return l.readyz()
}

// M1: a binary goes on after a migration that says it may, and can start again.
func TestAdditiveMigration(t *testing.T) {
	c := newReviewed(t)
	p := c.ask(closeBody)
	c.approve(p)
	if err := c.later(map[string]string{future(1, "later"): additive}); err != nil {
		t.Fatal(err)
	}
	want(t, c.call(getBody), 200, "completed")
	if got := c.settled(); got != 200 {
		t.Errorf("readyz %d", got)
	}
	c.start()
	want(t, c.resume(p, closeBody), 200, "completed")
	if done, err := migrate(t.Context(), c.config); err != nil || len(done) != 0 {
		t.Errorf("migrate: %v %v", done, err)
	}
	c.checkLedger()
}

// M1: a binary that does not fit decides nothing, changes nothing and says why.
func TestIncompatibleSchema(t *testing.T) {
	insert := func(n int, name, compatible string) string {
		return fmt.Sprintf(`INSERT INTO aegis.schema_migrations (version, name, checksum, compatible_from) VALUES (%d, '%s', 'x', %s);`, known()+n, future(n, name), compatible)
	}
	for name, change := range map[string]string{
		"newer": insert(1, "breaking", fmt.Sprint(known()+1)) + insert(2, "additive", "1"),
		// An earlier release or a hand may leave a row without a statement.
		"silent": insert(1, "silent", "NULL"),
		"older":  fmt.Sprintf(`DELETE FROM aegis.schema_migrations WHERE version = %d`, known()),
	} {
		t.Run(name, func(t *testing.T) {
			c := newReviewed(t)
			p, q := c.ask(closeBody), c.ask(closing("INC-1043", 1))
			c.approve(p)
			again := c.callback("lab-reviewer", c.rita.cookie)
			before, revisions := c.tickets.Stats().Requests, c.count(`SELECT max(revision) FROM aegis.integration_revisions`)
			c.exec(change)
			want(t, c.call(getBody), 503, "storage_unavailable")
			want(t, c.resume(p, closeBody), 503, "storage_unavailable")
			want(t, c.rita.vote(q.approval, "1", "approve", "matches_ticket"), 503, "storage_unavailable")
			want(t, c.grant(c.otto, allowRead), 503, "storage_unavailable")
			if got := c.settled(); got != 503 {
				t.Errorf("readyz %d", got)
			}
			_, start := build(t.Context(), c.config, logger())
			path := t.TempDir() + "/changes.json"
			write(t, path, strings.Replace(`{"people":[],"integrations":`+ticketsIntegration+`}`, "Lab ticket", "Other ticket", 1))
			_, change := apply(t.Context(), c.config, path)
			_, seeded := seed(t.Context(), c.config)
			for what, err := range map[string]error{"start": start, "apply": change, "seed": seeded, "unfreeze": unfreeze(t.Context(), c.config)} {
				if err == nil || !strings.Contains(err.Error(), "database schema is version") {
					t.Errorf("%s: %v", what, err)
				}
			}
			if c.tickets.Stats().Requests != before || c.count(`SELECT max(revision) FROM aegis.integration_revisions`) != revisions || c.count(`SELECT max(revision) FROM aegis.policies`) != 2 {
				t.Error("something changed")
			}
			if !strings.Contains(c.logs.String(), "this binary does not fit the database schema") {
				t.Error("the log does not say why")
			}
			// A new sign-in says why it is refused and leaves the session alone.
			logged := c.logs.Len()
			if to := again().header.Get("Location"); to != "/?signin_error=unavailable" || c.live("rita") != 1 {
				t.Errorf("sign-in again: %s, %d sessions", to, c.live("rita"))
			}
			if !strings.Contains(c.logs.String()[logged:], "this binary does not fit the database schema") {
				t.Error("the log does not say why the sign-in failed")
			}
			// Signing out only takes access away, so it works all the same.
			if r := c.otto.do("DELETE", "/api/v1/session", ""); r.status != 204 || c.live("otto") != 0 {
				t.Errorf("sign-out: %d %s, %d sessions", r.status, r.body, c.live("otto"))
			}
		})
	}
}

// M1: no permit follows the commit of a migration that excludes this binary,
// even if calls already wait for the configuration lock. The second one after it
// needs only the first, so its own number is not the requirement.
func TestMigrationUnderLoad(t *testing.T) {
	for name, statement := range map[string]string{"states the one before": fmt.Sprintf("-- aegis:compatible-from %d\n", known()+1), "states nothing": ""} {
		t.Run(name, func(t *testing.T) {
			c := newReviewed(t)
			six := map[string]string{future(1, "later"): additive}
			if err := c.later(six); err != nil {
				t.Fatal(err)
			}
			var stop atomic.Bool
			var done atomic.Int64
			var wg sync.WaitGroup
			for range 6 {
				wg.Go(func() {
					for !stop.Load() {
						if c.call(getBody).status == 200 {
							done.Add(1)
						}
					}
				})
			}
			time.Sleep(300 * time.Millisecond)
			six[future(2, "breaking")] = statement + "ALTER TABLE aegis.calls ADD COLUMN later text;\nSELECT pg_sleep(0.3);"
			err := c.later(six)
			requests := c.tickets.Stats().Requests
			time.Sleep(300 * time.Millisecond)
			stop.Store(true)
			wg.Wait()
			if err != nil || done.Load() == 0 {
				t.Fatalf("migrate: %v, %d calls before", err, done.Load())
			}
			at := c.count(`SELECT max(seq) FROM aegis.events WHERE kind = 'schema.migrated'`)
			if n := c.count(`SELECT count(*) FROM aegis.events WHERE kind = 'call.permitted' AND seq > $1`, at); n != 0 {
				t.Errorf("%d permits after the migration", n)
			}
			// A call that was permitted before may still arrive.
			if n := c.tickets.Stats().Requests - requests; n > 6 {
				t.Errorf("%d requests after the migration", n)
			}
		})
	}
}

// A backup may hold the migration table while migrate runs.
func TestMigrateDuringBackup(t *testing.T) {
	l := newLab(t)
	attempt := func() error {
		dump, err := l.db.Admin(t).Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = dump.Rollback(t.Context()) }()
		if _, err := dump.Exec(t.Context(), `LOCK TABLE aegis.schema_migrations IN ACCESS SHARE MODE`); err != nil {
			t.Fatal(err)
		}
		_, err = migrate(t.Context(), l.config)
		return err
	}
	if err := attempt(); err != nil {
		t.Errorf("nothing to do: %v", err)
	}
	// As an earlier release left it.
	l.exec(`ALTER TABLE aegis.schema_migrations DROP COLUMN compatible_from`)
	if err := attempt(); err == nil || !strings.Contains(err.Error(), "another session reads the migration table") {
		t.Errorf("column missing: %v", err)
	}
	if _, err := migrate(t.Context(), l.config); err != nil {
		t.Errorf("afterwards: %v", err)
	}
}
