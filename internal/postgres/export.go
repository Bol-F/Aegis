package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// ExportStore uses the aegis_export role.
type ExportStore struct{ *DB }

// Range streams events after a sequence in ledger order from one snapshot. It
// returns the head at that snapshot and the tag that precedes the range.
func (s ExportStore) Range(ctx context.Context, after int64, emit func(ports.LedgerRecord) error, begin func(head model.Head, previous []byte) error) error {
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
		var previous []byte // nil at the start of the ledger
		if after > 0 {
			if err := tx.QueryRow(ctx, `SELECT tag FROM aegis.events WHERE seq = $1`, after).Scan(&previous); err != nil {
				return classify(err)
			}
		}
		if err := begin(head, previous); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT payload::text, tag FROM aegis.events WHERE seq > $1 ORDER BY seq`, after)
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
