// Package postgres implements the storage ports. It contains no policy.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Bol-F/Aegis/internal/ports"
)

// Options describes one role's pool.
type Options struct {
	Host, Database, User, Password, SSLMode, RootCert string
	Port                                              int
	MaxConns                                          int32
	// Timeout bounds lock and statement waits.
	Timeout time.Duration
	// Stall ends a session that is idle inside a transaction for this long.
	// Its locks would otherwise last as long as the stalled process. Zero sets
	// no limit.
	Stall time.Duration
}

// DB is one role's connection pool, bound to a single tenant.
type DB struct {
	pool    *pgxpool.Pool
	tenant  string
	timeout string
	known   int // the newest migration of this binary
}

// Knows sets the newest migration that this binary knows. A transaction that
// decides anything refuses a schema that needs a newer one.
func (d *DB) Knows(version int) { d.known = version }

// Open configures a pool. It connects lazily.
func Open(ctx context.Context, o Options, tenant uuid.UUID) (*DB, error) {
	cfg, err := poolConfig(o)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, redact(err)
	}
	return &DB{pool: pool, tenant: tenant.String(), timeout: strconv.FormatInt(o.Timeout.Milliseconds(), 10)}, nil
}

func poolConfig(o Options) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig("")
	if err != nil {
		return nil, err
	}
	base, err := pgx.ParseConfig(fmt.Sprintf("host=%s port=%d dbname=%s user=%s sslmode=%s sslrootcert='%s'",
		o.Host, o.Port, o.Database, o.User, o.SSLMode, o.RootCert))
	if err != nil {
		return nil, redact(err)
	}
	base.Password = o.Password
	base.ConnectTimeout = 3 * time.Second
	base.RuntimeParams["application_name"] = "aegis"
	// Never inherit a weaker durability default for this role.
	base.RuntimeParams["synchronous_commit"] = "on"
	base.RuntimeParams["timezone"] = "UTC"
	if o.Stall > 0 {
		base.RuntimeParams["idle_in_transaction_session_timeout"] = strconv.FormatInt(o.Stall.Milliseconds(), 10)
	}
	cfg.ConnConfig = base
	if o.MaxConns > 0 {
		cfg.MaxConns = o.MaxConns
	}
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.AfterConnect = func(_ context.Context, c *pgx.Conn) error {
		registerUUID(c.TypeMap())
		return nil
	}
	return cfg, nil
}

// redact keeps connection strings out of errors.
func redact(err error) error {
	if _, ok := errors.AsType[*pgconn.ParseConfigError](err); ok {
		return errors.New("invalid database configuration")
	}
	return err
}

// Close releases the pool.
func (d *DB) Close() { d.pool.Close() }

const scopeSQL = `SELECT set_config('aegis.tenant_id', $1, true), set_config('lock_timeout', $2, true), set_config('statement_timeout', $2, true)`

// patience is how long the server may work for ctx: as long as the caller
// waits, or the default of the pool.
func (d *DB) patience(ctx context.Context) string {
	deadline, ok := ctx.Deadline()
	if !ok {
		return d.timeout
	}
	return strconv.FormatInt(max(1, time.Until(deadline).Milliseconds()), 10)
}

// tx runs fn in one Read Committed transaction with the tenant set locally.
// Read Committed is required: each statement after the configuration lock must
// see everything committed before the lock was granted.
func (d *DB) tx(ctx context.Context, fn func(context.Context, pgx.Tx) error) error {
	return d.begin(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, fn)
}

// snapshot runs reads that must all see the same moment.
func (d *DB) snapshot(ctx context.Context, fn func(context.Context, pgx.Tx) error) error {
	return d.begin(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, fn)
}

func (d *DB) begin(ctx context.Context, options pgx.TxOptions, fn func(context.Context, pgx.Tx) error) error {
	conn, err := d.acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	tx, err := conn.BeginTx(ctx, options)
	if err != nil {
		return unavailable(err)
	}
	defer func() {
		// A no-op after commit. A failed rollback closes the connection.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	if _, err := tx.Exec(ctx, scopeSQL, d.tenant, d.patience(ctx)); err != nil {
		return unavailable(err)
	}
	if err := fn(ctx, tx); err != nil {
		return classify(err)
	}
	if err := tx.Commit(ctx); err != nil {
		// Only a plain error confirms the rollback. A server that ends the session
		// may have committed before.
		if pg, ok := errors.AsType[*pgconn.PgError](err); (ok && pg.SeverityUnlocalized == "ERROR") || errors.Is(err, pgx.ErrTxCommitRollback) {
			return unavailable(err)
		}
		_ = conn.Conn().Close(context.WithoutCancel(ctx))
		return fmt.Errorf("%w: %w", ports.ErrCommitUncertain, err)
	}
	return nil
}

// acquire distinguishes a full pool from an unreachable server.
func (d *DB) acquire(ctx context.Context) (*pgxpool.Conn, error) {
	conn, err := d.pool.Acquire(ctx)
	if err == nil {
		return conn, nil
	}
	if s := d.pool.Stat(); errors.Is(err, context.DeadlineExceeded) && s.AcquiredConns() >= s.MaxConns() {
		return nil, fmt.Errorf("%w: %w", ports.ErrBusy, err)
	}
	return nil, unavailable(err)
}

// query runs one read in a single round trip. The batch is one implicit
// transaction, so the tenant setting cannot outlive it.
func (d *DB) query(ctx context.Context, scan func(pgx.Rows) error, sql string, args ...any) error {
	b := &pgx.Batch{}
	b.Queue(scopeSQL, d.tenant, d.patience(ctx))
	b.Queue(sql, args...)
	conn, err := d.acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	res := conn.SendBatch(ctx, b)
	defer func() { _ = res.Close() }()
	if _, err := res.Exec(); err != nil {
		return unavailable(err)
	}
	rows, err := res.Query()
	if err != nil {
		return unavailable(err)
	}
	defer rows.Close()
	if err := scan(rows); err != nil {
		return classify(err)
	}
	rows.Close()
	return classify(rows.Err())
}

// one scans exactly one row or returns ErrNotFound.
func one(dest ...any) func(pgx.Rows) error {
	return func(rows pgx.Rows) error {
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return err
			}
			return ports.ErrNotFound
		}
		return rows.Scan(dest...)
	}
}

func unavailable(err error) error { return fmt.Errorf("%w: %w", ports.ErrUnavailable, err) }

// classify maps driver errors to port errors and passes others through.
func classify(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.ErrNotFound
	}
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok {
		if pg.Code == "23505" {
			switch pg.ConstraintName {
			case "calls_one_open_review":
				return fmt.Errorf("%w: %w", ports.ErrReviewOpen, err)
			case "calls_one_open_write":
				return fmt.Errorf("%w: %w", ports.ErrWriteOpen, err)
			}
			return fmt.Errorf("%w: %w", ports.ErrConflict, err)
		}
		return unavailable(err)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || pgconn.Timeout(err) || pgconn.SafeToRetry(err) {
		return unavailable(err)
	}
	if _, ok := errors.AsType[*pgconn.ConnectError](err); ok {
		return unavailable(err)
	}
	return err
}

// SchemaVersion returns the newest applied migration.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := d.query(ctx, one(&v), `SELECT coalesce(max(version), 0) FROM aegis.schema_migrations`)
	return v, err
}

// CheckDurability confirms that commits wait for storage.
func (d *DB) CheckDurability(ctx context.Context) error {
	var sync, fsync string
	if err := d.query(ctx, one(&sync, &fsync), `SELECT current_setting('synchronous_commit'), current_setting('fsync')`); err != nil {
		return err
	}
	if sync == "off" || fsync != "on" {
		return errors.New("the database does not guarantee durable commits")
	}
	return nil
}

// uuidValue adapts the standard library UUID to the driver.
type uuidValue uuid.UUID

func (u *uuidValue) ScanUUID(v pgtype.UUID) error {
	if !v.Valid {
		return errors.New("cannot scan NULL into a UUID")
	}
	*u = uuidValue(v.Bytes)
	return nil
}

func (u uuidValue) UUIDValue() (pgtype.UUID, error) { return pgtype.UUID{Bytes: u, Valid: true}, nil }

type encodeUUID struct{ next pgtype.EncodePlan }

func (p *encodeUUID) SetNext(n pgtype.EncodePlan) { p.next = n }
func (p *encodeUUID) Encode(v any, buf []byte) ([]byte, error) {
	return p.next.Encode(uuidValue(v.(uuid.UUID)), buf)
}

type scanUUID struct{ next pgtype.ScanPlan }

func (p *scanUUID) SetNext(n pgtype.ScanPlan) { p.next = n }
func (p *scanUUID) Scan(src []byte, dst any) error {
	return p.next.Scan(src, (*uuidValue)(dst.(*uuid.UUID)))
}

func registerUUID(m *pgtype.Map) {
	m.TryWrapEncodePlanFuncs = append([]pgtype.TryWrapEncodePlanFunc{func(v any) (pgtype.WrappedEncodePlanNextSetter, any, bool) {
		if u, ok := v.(uuid.UUID); ok {
			return &encodeUUID{}, uuidValue(u), true
		}
		return nil, nil, false
	}}, m.TryWrapEncodePlanFuncs...)
	m.TryWrapScanPlanFuncs = append([]pgtype.TryWrapScanPlanFunc{func(dst any) (pgtype.WrappedScanPlanNextSetter, any, bool) {
		if u, ok := dst.(*uuid.UUID); ok {
			return &scanUUID{}, (*uuidValue)(u), true
		}
		return nil, nil, false
	}}, m.TryWrapScanPlanFuncs...)
}
