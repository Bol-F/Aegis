package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
)

// ledger implements ports.LedgerTx through the owner's routines.
type ledger struct{ pgx.Tx }

func (l ledger) LockHead(ctx context.Context) (model.Head, error) {
	var h model.Head
	err := l.QueryRow(ctx, `SELECT seq, tag, key_id, database_time FROM aegis.lock_head()`).Scan(&h.Seq, &h.Tag, &h.KeyID, &h.Now)
	return h, classify(err)
}

func (l ledger) AppendEvent(ctx context.Context, payload, tag []byte) error {
	_, err := l.Exec(ctx, `SELECT aegis.append_event($1, $2)`, string(payload), tag)
	return classify(err)
}
