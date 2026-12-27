package postgres

import (
	"context"
	"math"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// ExportStore uses the aegis_export role.
type ExportStore struct{ *DB }

// Range streams the events after one sequence and through another in ledger
// order from one snapshot. Zero means the start and the end. begin gets the
// head at that snapshot, the position before the range and its tag.
func (s ExportStore) Range(ctx context.Context, after, through int64, emit func(ports.LedgerRecord) error, begin func(head model.Head, after int64, previous []byte) error) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return unavailable(err)
	}
	defer conn.Release()
	return pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('aegis.tenant_id', $1, true)`, s.tenant); err != nil {
			return err
		}
		var head model.Head
		if err := tx.QueryRow(ctx, `SELECT seq, tag, key_id, clock_timestamp() FROM aegis.audit_heads`).Scan(&head.Seq, &head.Tag, &head.KeyID, &head.Now); err != nil {
			return classify(err)
		}
		start, previous, err := startOf(ctx, tx) // nil at the start of the ledger
		if err != nil {
			return classify(err)
		}
		if after != 0 && after < start {
			return ports.ErrRemoved
		}
		if after = max(after, start); after > start {
			if err := tx.QueryRow(ctx, `SELECT tag FROM aegis.events WHERE seq = $1`, after).Scan(&previous); err != nil {
				return classify(err)
			}
		}
		if err := begin(head, after, previous); err != nil {
			return err
		}
		if through == 0 {
			// Not the head: events beyond it must show up as a mismatch.
			through = math.MaxInt64
		}
		rows, err := tx.Query(ctx, `SELECT payload::text, tag FROM aegis.events WHERE seq > $1 AND seq <= $2 ORDER BY seq`, after, through)
		if err != nil {
			return classify(err)
		}
		defer rows.Close()
		for rows.Next() {
			var payload string
			var tag []byte
			if err := rows.Scan(&payload, &tag); err != nil {
				return err
			}
			if err := emit(ports.LedgerRecord{Payload: []byte(payload), Tag: tag}); err != nil {
				return err
			}
		}
		return classify(rows.Err())
	})
}
