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

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/ports"
)

var migrationName = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.sql$`)

// Migration is one numbered file.
type Migration struct {
	Version  int
	Name     string
	SQL      string
	Checksum string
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
		sum := sha256.Sum256(data)
		out = append(out, Migration{Version: version, Name: e.Name(), SQL: string(data), Checksum: hex.EncodeToString(sum[:])})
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
			applied_at timestamptz NOT NULL DEFAULT clock_timestamp())`); err != nil {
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
	for v := range done {
		if v > len(all) {
			return nil, fmt.Errorf("the database has migration %d, which this binary does not know", v)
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
			if _, err := tx.Exec(ctx, m.SQL); err != nil {
				return fmt.Errorf("migration %s: %w", m.Name, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO aegis.schema_migrations (version, name, checksum) VALUES ($1, $2, $3)`, m.Version, m.Name, m.Checksum); err != nil {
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
