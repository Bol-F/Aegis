package postgres

import (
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
	// Intact reports whether a stored event is what was signed.
	Intact func(ports.LedgerRecord) bool
	// Follows reports whether the second event names the first as the one before.
	Follows func(first, second ports.LedgerRecord) bool
	// Keep saves the damaged event before it is replaced.
	Keep func(ports.LedgerRecord) error
}

// Repair replaces one event that is damaged or missing. It returns false if the
// stored event is intact. It signs nothing again: a wrong original could not
// pass the check of the verifier either.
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
		rows, err := tx.Query(ctx, `SELECT seq, payload::text, tag FROM aegis.events WHERE seq BETWEEN $1 - 1 AND $1 + 1`, in.Seq)
		if err != nil {
			return err
		}
		stored := map[int64]ports.LedgerRecord{}
		var seq int64
		var payload string
		var tag []byte
		if _, err := pgx.ForEachRow(rows, []any{&seq, &payload, &tag}, func() error {
			stored[seq] = ports.LedgerRecord{Payload: []byte(payload), Tag: append([]byte(nil), tag...)}
			return nil
		}); err != nil {
			return err
		}
		damaged, found := stored[in.Seq]
		if found && in.Intact(damaged) {
			return errUnchanged
		}
		// An event of another history can carry a valid signature too. A damaged
		// neighbour says nothing.
		if before, ok := stored[in.Seq-1]; ok && in.Intact(before) && !in.Follows(before, in.Good) {
			return fmt.Errorf("the event does not follow event %d of this ledger", in.Seq-1)
		}
		if after, ok := stored[in.Seq+1]; ok && in.Intact(after) && !in.Follows(in.Good, after) {
			return fmt.Errorf("event %d of this ledger does not follow the event", in.Seq+1)
		}
		was := "missing"
		if found {
			was = "changed"
			if err := in.Keep(damaged); err != nil {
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
