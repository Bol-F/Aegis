package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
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
// use already. The number then comes from the stored event, and genuine decides
// whether to believe it.
func (s OwnerStore) RotateAuditKey(ctx context.Context, in Rotation, record Append, genuine func(ports.LedgerRecord, int64) bool) (changed bool, through int64, err error) {
	changed, err = s.rotate(ctx, in, `SELECT key_id FROM aegis.audit_heads`, func(ctx context.Context, l ledger) error {
		// Each key has one period. Every key but the first came with a rotation.
		var used bool
		if err := l.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM (SELECT payload FROM aegis.events ORDER BY seq LIMIT 1) e WHERE payload ->> 'key_id' = $1)
			OR EXISTS (SELECT 1 FROM aegis.events WHERE kind = $2 AND payload -> 'safe_summary' ->> 'new_key_id' = $1)
			OR EXISTS (SELECT 1 FROM aegis.removals WHERE $1 = ANY(key_ids))`, in.New, model.KindAuditKeyRotated).Scan(&used); err != nil {
			return err
		}
		if used {
			return errors.New("the new key signed events before and was replaced, and a replaced key never comes back: use a new one")
		}
		// append_event moves the head to the new key.
		if err := record(ctx, l, offline(model.KindAuditKeyRotated, map[string]any{"new_key_id": in.New})); err != nil {
			return err
		}
		head, err := l.LockHead(ctx)
		through = head.Seq
		return err
	})
	if err != nil {
		return false, 0, err
	}
	if changed || in.Old == in.New {
		return changed, through, nil
	}
	var r ports.LedgerRecord
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT seq, payload, tag FROM aegis.events WHERE kind = $1 ORDER BY seq DESC LIMIT 1`, model.KindAuditKeyRotated).Scan(&through, &r.Payload, &r.Tag)
	})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !genuine(r, through) {
		return false, 0, errors.New("the new key is in use, but the configured key signed no event that gave the ledger to it")
	}
	return false, through, err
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
