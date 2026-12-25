package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
)

// errUnchanged ends a transaction that has nothing to do.
var errUnchanged = errors.New("unchanged")

// Rotation replaces one of the two keys that the database knows by its ID.
type Rotation struct {
	// Old is the key in use, and New takes its place.
	Old, New string
	// Cause ends the open reviews, which are bound to the old key. It is used
	// only for the action binding key.
	Cause string
}

// RotateAuditKey records the key that signs every later event. The old key signs
// that record, and through is its number. It returns false if the new key is in
// use already.
func (s OwnerStore) RotateAuditKey(ctx context.Context, in Rotation, record Append) (changed bool, through int64, err error) {
	changed, err = s.rotate(ctx, in, `SELECT key_id FROM aegis.audit_heads`, func(ctx context.Context, l ledger) error {
		// append_event moves the head to the new key.
		return record(ctx, l, offline(model.KindAuditKeyRotated, map[string]any{"new_key_id": in.New}))
	})
	if err != nil {
		return false, 0, err
	}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT coalesce(max(seq), 0) FROM aegis.events WHERE kind = $1`, model.KindAuditKeyRotated).Scan(&through)
	})
	return changed, through, err
}

// RotateBindingKey replaces the key of request digests and approvals. Open
// reviews end, because nobody could check their approval any more.
func (s OwnerStore) RotateBindingKey(ctx context.Context, in Rotation, record Append) (changed bool, reviews int, err error) {
	changed, err = s.rotate(ctx, in, `SELECT binding_key_id FROM aegis.tenants`, func(ctx context.Context, l ledger) error {
		a := applier{tx: l, record: func(e model.Event) error {
			e.ActorType = model.ActorOffline
			return record(ctx, l, e)
		}}
		if reviews, err = endReviews(ctx, a, in.Cause); err != nil {
			return err
		}
		if _, err := l.Exec(ctx, `UPDATE aegis.tenants SET binding_key_id = $1`, in.New); err != nil {
			return err
		}
		return a.record(model.Event{Kind: model.KindBindingKeyRotated, SafeSummary: map[string]any{"previous_key_id": in.Old, "new_key_id": in.New}})
	})
	return changed, reviews, err
}

func (s OwnerStore) rotate(ctx context.Context, in Rotation, current string, change func(context.Context, ledger) error) (changed bool, err error) {
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockConfiguration(ctx, tx, s.known); err != nil {
			return err
		}
		var now string
		var serving int
		if err := tx.QueryRow(ctx, current).Scan(&now); err != nil {
			return err
		}
		switch now {
		case in.New:
			return errUnchanged
		case in.Old:
		default:
			return fmt.Errorf("the database uses key %s, which is neither the configured nor the new key", now)
		}
		// A running gateway holds the old key in memory. It could not record how
		// its open calls end.
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND usename IN ('aegis_enforce', 'aegis_manage')`).Scan(&serving); err != nil {
			return err
		}
		if serving != 0 {
			return errors.New("a gateway is still connected to the database, stop every gateway first")
		}
		changed = true
		return change(ctx, ledger{tx})
	})
	if errors.Is(err, errUnchanged) {
		return false, nil
	}
	return changed && err == nil, err
}
