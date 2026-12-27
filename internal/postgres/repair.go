package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Repair puts the signed original of one event back.
type Repair struct {
	Seq int64
	// Good is the original, whose signature was checked.
	Good ports.LedgerRecord
	// Same reports whether a stored event is the original.
	Same func(stored ports.LedgerRecord) bool
	// Next reports whether the stored event after it is authentic and names the
	// original as the one before.
	Next func(stored ports.LedgerRecord) bool
	// Keep saves the damaged event before it is replaced.
	Keep func(ports.LedgerRecord) error
}

// Repair replaces one event that is damaged or missing. It returns false if the
// original is stored already. A valid signature does not show that an event
// belongs to this ledger: a lost history of the same installation has valid
// signatures too. Only the next event, or the head after the last one, proves
// that, because it names the tag of its predecessor.
func (s OwnerStore) Repair(ctx context.Context, in Repair, record Append) (bool, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockConfiguration(ctx, tx, s.known); err != nil {
			return err
		}
		l := ledger{tx}
		head, err := l.LockHead(ctx)
		if err != nil {
			return err
		}
		if in.Seq < 1 || in.Seq > head.Seq {
			return fmt.Errorf("the ledger has no event %d", in.Seq)
		}
		start, _, err := startOf(ctx, tx)
		if err != nil {
			return err
		}
		if in.Seq <= start {
			return fmt.Errorf("event %d was removed from the ledger after it was archived, so there is nothing to repair", in.Seq)
		}
		stored, found, err := event(ctx, tx, in.Seq)
		if err != nil {
			return err
		}
		if found && in.Same(stored) {
			return errUnchanged
		}
		if in.Seq == head.Seq {
			if !bytes.Equal(in.Good.Tag, head.Tag) {
				return fmt.Errorf("the ledger does not end with this event %d, so the export is from another history", in.Seq)
			}
		} else if next, ok, err := event(ctx, tx, in.Seq+1); err != nil {
			return err
		} else if !ok || !in.Next(next) {
			return fmt.Errorf("event %d does not confirm this event: repair event %d first if it is damaged too, otherwise the export is from another history", in.Seq+1, in.Seq+1)
		}
		was := "missing"
		if found {
			was = "changed"
			if err := in.Keep(stored); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO aegis.events (tenant_id, seq, payload, tag) VALUES (aegis.current_tenant(), $1, $2::jsonb, $3)
			ON CONFLICT (tenant_id, seq) DO UPDATE SET payload = excluded.payload, tag = excluded.tag`, in.Seq, string(in.Good.Payload), in.Good.Tag); err != nil {
			return err
		}
		return record(ctx, l, offline(model.KindLedgerRepaired, map[string]any{"repaired_seq": strconv.FormatInt(in.Seq, 10), "was": was}))
	})
	if errors.Is(err, errUnchanged) {
		return false, nil
	}
	return err == nil, err
}

func event(ctx context.Context, tx pgx.Tx, seq int64) (out ports.LedgerRecord, found bool, err error) {
	var payload string
	err = tx.QueryRow(ctx, `SELECT payload::text, tag FROM aegis.events WHERE seq = $1`, seq).Scan(&payload, &out.Tag)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, false, nil
	}
	out.Payload = []byte(payload)
	return out, err == nil, err
}
