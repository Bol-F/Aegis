package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Bol-F/Aegis/internal/ports"
)

var migrationName = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)

// Migration is one numbered file.
type Migration struct {
	Version  int
	Name     string
	SQL      string
	Checksum string
	// CompatibleFrom is the oldest schema version that a binary must know to
	// work with the database after this migration.
	CompatibleFrom int
}

// compatible finds the statement of a migration that older binaries survive:
//
//	-- aegis:compatible-from 5
//
// Without it, only binaries that know the migration may use the database.
var compatible = regexp.MustCompile(`(?m)^-- aegis:(.*)$`)

func compatibleFrom(version int, sql string) (int, error) {
	found := compatible.FindAllStringSubmatch(sql, -1)
	if len(found) == 0 {
		return version, nil
	}
	value, ok := strings.CutPrefix(strings.TrimSpace(found[0][1]), "compatible-from ")
	from, err := strconv.Atoi(value)
	if len(found) > 1 || !ok || err != nil || from < 1 || from > version {
		return 0, fmt.Errorf("migration %d has no valid compatible-from statement", version)
	}
	return from, nil
}

// Supports compares the database with the newest migration that a binary
// knows. needs is the largest statement of the migrations it does not know.
func Supports(known, have, needs int) error {
	switch {
	case have < known:
		return fmt.Errorf("the database schema is version %d and this binary needs %d: run aegis migrate", have, known)
	case have > known && needs > known:
		return fmt.Errorf("the database schema is version %d and works only with a binary that knows version %d, this one knows %d: install a newer release again", have, needs, known)
	}
	return nil
}

// schemaState reads the newest version and what it needs of a binary that
// knows version $1.
const schemaState = `(SELECT coalesce(max(version), 0) FROM aegis.schema_migrations), ` + needs

// needs reads the requirement of the migrations after a version. A row that
// states nothing needs a binary that knows it. The column is read through JSON
// because a database that an earlier release migrated does not have it.
const needs = `(SELECT coalesce(max(coalesce((to_jsonb(m) ->> 'compatible_from')::integer, m.version)), 0) FROM aegis.schema_migrations m WHERE m.version > $1)`

// checkSchema refuses in a transaction what CheckSchema refuses at a start. It
// runs after the configuration lock, so it sees every finished migration.
func checkSchema(ctx context.Context, tx pgx.Tx, known int) error {
	var have, least int
	if err := tx.QueryRow(ctx, `SELECT `+schemaState, known).Scan(&have, &least); err != nil {
		return classify(err)
	}
	return unusable(Supports(known, have, least))
}

func unusable(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w: %w", ports.ErrUnavailable, ports.ErrSchema, err)
}

// CheckSchema refuses a database that this binary must not use.
func (d *DB) CheckSchema(ctx context.Context, known int) error {
	var have, least int
	if err := d.query(ctx, one(&have, &least), `SELECT `+schemaState, known); err != nil {
		return err
	}
	return Supports(known, have, least)
}

// LoadMigrations reads and orders the numbered files.
func LoadMigrations(files fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, err
	}
	var out []Migration
	for _, e := range entries {
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		data, err := fs.ReadFile(files, e.Name())
		if err != nil {
			return nil, err
		}
		version, _ := strconv.Atoi(m[1])
		from, err := compatibleFrom(version, string(data))
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		out = append(out, Migration{Version: version, Name: e.Name(), SQL: string(data), Checksum: hex.EncodeToString(sum[:]), CompatibleFrom: from})
	}
	slices.SortFunc(out, func(a, b Migration) int { return a.Version - b.Version })
	for i, m := range out {
		if m.Version != i+1 {
			return nil, fmt.Errorf("migration %d is missing or duplicated", i+1)
		}
	}
	return out, nil
}

// migrationLock serializes concurrent runs. The value is arbitrary and fixed.
const migrationLock = 7261092026

// Migrate applies pending migrations, each in its own transaction. applied is
// called inside that transaction, but only if the tenant already exists: the
// first migration runs before there is a ledger to write to.
func (d *DB) Migrate(ctx context.Context, all []Migration, applied func(context.Context, ports.LedgerTx, Migration) error) ([]Migration, error) {
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, int64(migrationLock)); err != nil {
		return nil, unavailable(err)
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, int64(migrationLock))
	}()
	if _, err := conn.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS aegis;
		CREATE TABLE IF NOT EXISTS aegis.schema_migrations (
			version integer PRIMARY KEY, name text NOT NULL, checksum text NOT NULL,
			applied_at timestamptz NOT NULL DEFAULT clock_timestamp());
		DO $$ BEGIN
			-- ALTER waits for every reader, also if it has nothing to do.
			IF NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'aegis.schema_migrations'::regclass AND attname = 'compatible_from' AND NOT attisdropped) THEN
				SET LOCAL lock_timeout = '3s';
				ALTER TABLE aegis.schema_migrations ADD COLUMN compatible_from integer CHECK (compatible_from BETWEEN 1 AND version);
			END IF;
		END $$`); err != nil {
		if e, ok := errors.AsType[*pgconn.PgError](err); ok && e.Code == "55P03" {
			return nil, errors.New("another session reads the migration table, for example a backup: try again when it has ended")
		}
		return nil, err
	}
	rows, err := conn.Query(ctx, `SELECT version, checksum FROM aegis.schema_migrations ORDER BY version`)
	if err != nil {
		return nil, err
	}
	done := map[int]string{}
	for rows.Next() {
		var v int
		var sum string
		if err := rows.Scan(&v, &sum); err != nil {
			return nil, err
		}
		done[v] = sum
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var have, least int
	if err := conn.QueryRow(ctx, `SELECT (SELECT coalesce(max(version), 0) FROM aegis.schema_migrations), `+needs, len(all)).Scan(&have, &least); err != nil {
		return nil, err
	}
	if have > len(all) {
		if err := Supports(len(all), have, least); err != nil {
			return nil, err
		}
	}
	var out []Migration
	for _, m := range all {
		if sum, ok := done[m.Version]; ok {
			if sum != m.Checksum {
				return out, fmt.Errorf("migration %s changed after it was applied", m.Name)
			}
			continue
		}
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT set_config('aegis.tenant_id', $1, true)`, d.tenant); err != nil {
				return err
			}
			var least int
			if err := tx.QueryRow(ctx, `SELECT `+needs, 0).Scan(&least); err != nil {
				return err
			}
			if m.CompatibleFrom > least {
				// Running processes must not decide anything after this commit.
				// The key exists since migration 5.
				if _, err := tx.Exec(ctx, `DO $$ BEGIN IF to_regprocedure('aegis.configuration_key()') IS NOT NULL THEN PERFORM pg_advisory_xact_lock(aegis.configuration_key()); END IF; END $$`); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, m.SQL); err != nil {
				return fmt.Errorf("migration %s: %w", m.Name, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO aegis.schema_migrations (version, name, checksum, compatible_from) VALUES ($1, $2, $3, $4)`, m.Version, m.Name, m.Checksum, m.CompatibleFrom); err != nil {
				return err
			}
			var tenant bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM aegis.audit_heads)`).Scan(&tenant); err != nil {
				return err
			}
			if !tenant {
				return nil
			}
			if applied == nil {
				return errors.New("an existing ledger needs the audit signing key to record this migration")
			}
			return applied(ctx, ledger{tx}, m)
		})
		if err != nil {
			return out, err
		}
		out = append(out, m)
	}
	return out, nil
}
