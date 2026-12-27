package postgres

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// ledgerStart is the last event that was removed, or zero without a tag.
const ledgerStart = `(SELECT coalesce(max(through_seq), 0) AS seq, (array_agg(through_tag ORDER BY through_seq DESC))[1] AS tag FROM aegis.removals)`

func startOf(ctx context.Context, tx pgx.Tx) (seq int64, tag []byte, err error) {
	err = tx.QueryRow(ctx, `SELECT s.seq, s.tag FROM `+ledgerStart+` s`).Scan(&seq, &tag)
	return seq, tag, err
}

// Removable is the part of the ledger that may be removed now.
type Removable struct {
	// Start is the last event that was removed before, with its tag.
	Start    int64
	StartTag []byte
	// Before is the start of the ledger until the newest removal.
	Before    int64
	BeforeTag []byte
	// Through is the last event that may go, or Start if none may.
	Through int64
	// Why names what keeps the next event.
	Why string
}

// trimGuard serializes two removals. The value is arbitrary and fixed.
const trimGuard = 7261092027

// trimMost bounds one removal, so it ends well before its deadline.
const trimMost = 500_000

// openStates are the states of a call that can still change.
const openStates = `('pending', 'approved', 'dispatching', 'unknown')`

// Removable finds the oldest events that nobody needs any more. confirmed
// demands that the verifier has seen them.
func (s OwnerStore) Removable(ctx context.Context, age time.Duration, confirmed bool) (out Removable, err error) {
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if out, err = removable(ctx, tx, age, confirmed); err != nil {
			return err
		}
		return errLook
	})
	if errors.Is(err, errLook) {
		err = nil
	}
	return out, err
}

// undisputed returns the event through which the verifier confirmed the ledger.
// Nothing is removed while anyone doubts it.
func undisputed(ctx context.Context, tx pgx.Tx, confirmed bool) (checked int64, err error) {
	var frozen, verified bool
	err = tx.QueryRow(ctx, `SELECT t.frozen_at IS NOT NULL, coalesce(n.status = 'verified', false), coalesce(n.seq, 0)
		FROM aegis.tenants t LEFT JOIN LATERAL (SELECT status, seq FROM aegis.checkpoints ORDER BY reported_at DESC LIMIT 1) n ON true`).
		Scan(&frozen, &verified, &checked)
	switch {
	case err != nil:
		return 0, err
	case frozen:
		return 0, errors.New("dispatch is frozen, so first find out why: the oldest events may be evidence")
	case confirmed && !verified:
		return 0, errors.New("the newest report of the verifier does not confirm the ledger")
	}
	return checked, nil
}

const tooYoung = "the next event is not old enough"

func removable(ctx context.Context, tx pgx.Tx, age time.Duration, confirmed bool) (out Removable, err error) {
	if out.Start, out.StartTag, err = startOf(ctx, tx); err != nil {
		return out, err
	}
	if err := tx.QueryRow(ctx, `SELECT through_seq, through_tag FROM aegis.removals WHERE through_seq < $1 ORDER BY through_seq DESC LIMIT 1`, out.Start).
		Scan(&out.Before, &out.BeforeTag); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	checked, err := undisputed(ctx, tx, confirmed)
	if err != nil {
		return out, err
	}
	var cutoff time.Time
	var open int64
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp() - $1::interval,
			coalesce((SELECT min(e.seq) FROM aegis.calls c JOIN aegis.events e ON e.tenant_id = c.tenant_id AND e.call_id = c.id WHERE c.state IN `+openStates+`), 0)`, age).
		Scan(&cutoff, &open); err != nil {
		return out, err
	}
	err = tx.QueryRow(ctx, `SELECT seq FROM aegis.events WHERE at < $1 ORDER BY at DESC, seq DESC LIMIT 1`, cutoff.UTC().Format(model.TimeFormat)).Scan(&out.Through)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	out.Why = tooYoung
	if out.Through > out.Start+trimMost {
		out.Through, out.Why = out.Start+trimMost, fmt.Sprintf("one removal takes at most %d events", trimMost)
	}
	// The clock may have been wrong for a while, so a young event can come before
	// an old one.
	var young *int64
	if err := tx.QueryRow(ctx, `SELECT min(seq) FROM aegis.events WHERE seq <= $1 AND at >= $2`, out.Through, cutoff.UTC().Format(model.TimeFormat)).Scan(&young); err != nil {
		return out, err
	}
	if young != nil {
		out.Through, out.Why = *young-1, tooYoung
	}
	if confirmed && checked < out.Through {
		out.Through, out.Why = checked, "the verifier has not confirmed the next event"
	}
	if open != 0 && open <= out.Through {
		out.Through, out.Why = open-1, fmt.Sprintf("event %d belongs to a call whose outcome is still open", open)
	}
	out.Through = max(out.Through, out.Start)
	return out, nil
}

// Trim removes the events through one position. The caller checked the archive
// that holds them. Calls and their reviews stay: a call proves that its retry
// key was used, and without it a repeated request would be sent again.
type Trim struct {
	Through int64
	Tag     []byte
	// Same reports whether the stored events are the ones of the archive. Events
	// that were changed after the archive was made are evidence.
	Same func(stored iter.Seq[ports.LedgerRecord]) bool
	// KeyIDs are the audit keys that signed the removed events.
	KeyIDs []string
	// Digest names the archive in the ledger.
	Digest string
	// Age and Confirmed are the conditions of Removable.
	Age       time.Duration
	Confirmed bool
	// Version is the schema version that a binary needs afterwards.
	Version int
	// Commit removes the events. Without it they are only compared and counted.
	Commit bool
}

// Trim runs in one transaction and returns how many events it removed, or zero
// if they were removed before. Decisions go on while it deletes, and stop only
// for the last step.
func (s OwnerStore) Trim(ctx context.Context, in Trim, record Append) (removed int64, err error) {
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(trimGuard)); err != nil {
			return err
		}
		start, startTag, err := startOf(ctx, tx)
		if err != nil {
			return err
		}
		if in.Through == start && bytes.Equal(in.Tag, startTag) {
			return errLook
		}
		may, err := removable(ctx, tx, in.Age, in.Confirmed)
		switch {
		case err != nil:
			return err
		case in.Through <= may.Start:
			return fmt.Errorf("the events through %d were removed before", may.Start)
		case in.Through > may.Through:
			return fmt.Errorf("only events through %d may be removed now, because %s", may.Through, may.Why)
		}
		same, err := compare(ctx, tx, in)
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("the ledger does not hold the same events through %d as the archive, so find out why before anything is removed", in.Through)
		}
		if !in.Commit {
			// Nothing is signed for a look: the signature of a removal that did not
			// happen could be stolen.
			removed = in.Through - start
			return errLook
		}
		var at string // the database takes it from the event
		if err := tx.QueryRow(ctx, `SELECT at FROM aegis.events WHERE seq = $1`, in.Through).Scan(&at); err != nil {
			return err
		}
		events, err := tx.Exec(ctx, `DELETE FROM aegis.events WHERE seq <= $1`, in.Through)
		if err != nil {
			return err
		}
		if removed = events.RowsAffected(); removed != in.Through-start {
			return errors.New("the ledger changed meanwhile, so nothing was removed")
		}

		// A closed call never opens again, but the verifier can report meanwhile.
		// From here on it waits, and so does every decision.
		if err := lockConfiguration(ctx, tx, s.known); err != nil {
			return err
		}
		if _, err := undisputed(ctx, tx, in.Confirmed); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO aegis.removals (tenant_id, through_seq, through_tag, through_at, key_ids) VALUES (aegis.current_tenant(), $1, $2, $3::timestamptz, $4)`,
			in.Through, in.Tag, at, in.KeyIDs); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE aegis.schema_migrations SET compatible_from = $1 WHERE version = $1`, in.Version); err != nil {
			return err
		}
		if err := record(ctx, ledger{tx}, offline(model.KindLedgerTrimmed, map[string]any{model.SummaryRemovedSeq: strconv.FormatInt(in.Through, 10),
			model.SummaryRemovedTag: hex.EncodeToString(in.Tag), "archive_sha256": in.Digest})); err != nil {
			return err
		}
		return nil
	})
	if errors.Is(err, errLook) {
		err = nil
	}
	return removed, err
}

// compare reads the events that would go in their order.
func compare(ctx context.Context, tx pgx.Tx, in Trim) (same bool, err error) {
	rows, err := tx.Query(ctx, `SELECT payload::text, tag FROM aegis.events WHERE seq <= $1 ORDER BY seq`, in.Through)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	same = in.Same(func(yield func(ports.LedgerRecord) bool) {
		for rows.Next() {
			var payload string
			var tag []byte
			if err = rows.Scan(&payload, &tag); err != nil || !yield(ports.LedgerRecord{Payload: []byte(payload), Tag: tag}) {
				return
			}
		}
	})
	rows.Close()
	return same, cmp.Or(err, rows.Err())
}

// Removed returns the time of the newest event that the owner removed, or nil.
func (s ManageStore) Removed(ctx context.Context) (through *time.Time, err error) {
	err = s.query(ctx, one(&through), `SELECT max(through_at) FROM aegis.removals`)
	return through, err
}

// DatabaseSize is what the tables and indexes take on the disk, without the
// write-ahead log.
func (s ManageStore) DatabaseSize(ctx context.Context) (size int64, err error) {
	err = s.query(ctx, one(&size), `SELECT pg_database_size(current_database())`)
	return size, err
}
