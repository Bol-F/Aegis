package postgres

import (
	"context"
	"errors"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// reviewColumns reads a review together with the configuration it was bound to
// and the configuration that applies now.
const reviewColumns = `ap.id, ap.call_id, ap.state, ap.version, ap.binding, ap.created_at, ap.expires_at,
	ap.state IN ('pending', 'approved') AND ap.expires_at <= clock_timestamp(), ap.reviewer_id, ap.vote_reason, ap.voted_at, po.publisher_id,
	c.credential_epoch, ap.owner_id, c.policy_revision, c.integration_revision,
	a.status = 'active' AND a.standing_since <= ap.created_at, a.epoch, a.owner_id, coalesce(t.active_policy_revision, 0), i.active_revision,
	ap.reviewer_id IS NOT NULL AND aegis.vote_stands(ap.reviewer_id, ap.voted_at)`

const reviewFrom = ` FROM aegis.approvals ap
	JOIN aegis.calls c ON c.tenant_id = ap.tenant_id AND c.id = ap.call_id
	JOIN aegis.agents a ON a.tenant_id = c.tenant_id AND a.id = c.agent_id
	JOIN aegis.integrations i ON i.tenant_id = c.tenant_id AND i.id = c.integration_id
	JOIN aegis.policies po ON po.tenant_id = c.tenant_id AND po.revision = c.policy_revision
	JOIN aegis.tenants t ON t.id = ap.tenant_id `

func reviewFields(r *ports.Review) []any {
	return []any{&r.ID, &r.CallID, &r.State, &r.Version, &r.Binding, &r.CreatedAt, &r.ExpiresAt, &r.Overdue,
		&r.ReviewerID, &r.VoteReason, &r.VotedAt, &r.PublisherID,
		&r.Bound.Epoch, &r.Bound.OwnerID, &r.Bound.PolicyRevision, &r.Bound.IntegrationRevision,
		&r.Current.AgentActive, &r.Current.Epoch, &r.Current.OwnerID, &r.Current.PolicyRevision, &r.Current.IntegrationRevision, &r.VoteStands}
}

// lockReview takes the call lock before the review lock and reads both only
// after it holds them.
func lockReview(ctx context.Context, tx pgx.Tx, call uuid.UUID) (model.Call, ports.Review, error) {
	var c model.Call
	var r ports.Review
	for _, sql := range []string{`SELECT 1 FROM aegis.calls WHERE id = $1 FOR UPDATE`, `SELECT 1 FROM aegis.approvals WHERE call_id = $1 FOR UPDATE`} {
		if _, err := tx.Exec(ctx, sql, call); err != nil {
			return c, r, classify(err)
		}
	}
	if err := tx.QueryRow(ctx, `SELECT `+reviewColumns+reviewFrom+`WHERE ap.call_id = $1`, call).Scan(reviewFields(&r)...); err != nil {
		return c, r, classify(err)
	}
	err := tx.QueryRow(ctx, `SELECT `+callColumns+callFrom+`WHERE c.id = $1`, call).Scan(callFields(&c)...)
	return c, r, classify(err)
}

var _ ports.ReviewStore = ManageStore{}

const recordColumns = reviewColumns + `, a.slug, w.display_name, c.tool, c.resource, c.state, c.reason, i.id, i.slug, c.integration_revision,
	ir.connector, ir.target_ref, ir.target_label, c.matched_rules, c.safe_summary, v.display_name`

const recordFrom = reviewFrom + `
	JOIN aegis.integration_revisions ir ON ir.tenant_id = c.tenant_id AND ir.integration_id = c.integration_id AND ir.revision = c.integration_revision
	JOIN aegis.people w ON w.tenant_id = ap.tenant_id AND w.id = ap.owner_id
	LEFT JOIN aegis.people v ON v.tenant_id = ap.tenant_id AND v.id = ap.reviewer_id `

func recordFields(r *ports.ReviewRecord) []any {
	return append(reviewFields(&r.Review), &r.Agent, &r.Owner, &r.Tool, &r.Resource, &r.CallState, &r.CallReason, &r.Integration.ID, &r.Integration.Slug, &r.Integration.Revision,
		&r.Integration.Connector, &r.Integration.TargetRef, &r.TargetLabel, &r.MatchedRules, &r.Facts, &r.Reviewer)
}

// Reviews lists open or decided reviews. A review past its deadline is not
// open, even before the sweep has closed it.
func (s ManageStore) Reviews(ctx context.Context, open bool, limit int) ([]ports.ReviewRecord, error) {
	where := `WHERE NOT (ap.state IN ('pending', 'approved') AND ap.expires_at > clock_timestamp()) ORDER BY ap.created_at DESC LIMIT $1`
	if open {
		where = `WHERE ap.state IN ('pending', 'approved') AND ap.expires_at > clock_timestamp() ORDER BY ap.expires_at LIMIT $1`
	}
	return list(ctx, s.DB, recordFields, `SELECT `+recordColumns+recordFrom+where, limit)
}

// Review returns one review.
func (s ManageStore) Review(ctx context.Context, id uuid.UUID) (ports.ReviewRecord, error) {
	var r ports.ReviewRecord
	err := s.query(ctx, one(recordFields(&r)...), `SELECT `+recordColumns+recordFrom+`WHERE ap.id = $1`, id)
	return r, err
}

// staleReport is the age at which a missing report becomes a warning.
const staleReport = 10 * time.Minute

// Assurance reads what the independent verifier last reported.
func (s ManageStore) Assurance(ctx context.Context) (ports.LedgerAssurance, error) {
	var out ports.LedgerAssurance
	var seq *int64
	err := s.query(ctx, one(&out.FrozenAt, &out.FrozenReason, &out.Mismatch, &out.ReportedAt, &out.Stale, &seq, &out.CheckpointAt, &out.Database, &out.At), `
		SELECT t.frozen_at, t.frozen_reason, coalesce(n.status = 'mismatch', false), n.reported_at,
			coalesce(n.reported_at < clock_timestamp() - $1::interval, false), v.seq, v.reported_at, `+databaseIdentity+`, clock_timestamp()
		FROM aegis.tenants t
		LEFT JOIN LATERAL (SELECT status, reported_at FROM aegis.checkpoints ORDER BY reported_at DESC LIMIT 1) n ON true
		LEFT JOIN LATERAL (SELECT seq, reported_at FROM aegis.checkpoints WHERE status = 'verified' ORDER BY reported_at DESC LIMIT 1) v ON true`, staleReport)
	if seq != nil {
		out.CheckpointSeq = *seq
	}
	return out, err
}

// LedgerPage returns one range of the ledger from one snapshot. A payload over
// the limit is cut, which keeps it over the limit.
func (s ManageStore) LedgerPage(ctx context.Context, after int64, limit int) (ports.LedgerPage, error) {
	var out ports.LedgerPage
	err := s.query(ctx, func(rows pgx.Rows) error {
		for rows.Next() {
			var payload *string
			var tag []byte
			var start int64
			if err := rows.Scan(&start, &out.Head, &out.Now, &out.After, &out.Previous, &payload, &tag); err != nil {
				return err
			}
			if after != 0 && after < start {
				return ports.ErrRemoved
			}
			if payload != nil {
				out.Records = append(out.Records, ports.LedgerRecord{Payload: []byte(*payload), Tag: tag})
			}
		}
		return nil
	}, `SELECT s.seq, coalesce((SELECT max(seq) FROM aegis.events), 0), clock_timestamp(), greatest($1, s.seq),
			coalesce((SELECT tag FROM aegis.events WHERE seq = greatest($1, s.seq)), CASE WHEN s.seq >= $1 THEN s.tag END), e.payload, e.tag
		FROM `+ledgerStart+` s LEFT JOIN LATERAL (SELECT seq, left(payload::text, $3) AS payload, tag FROM aegis.events WHERE seq > greatest($1, s.seq) ORDER BY seq LIMIT $2) e ON true ORDER BY e.seq`, after, limit, model.MaxEvent+1)
	return out, err
}

// LedgerPosition returns the newest sequence and the database time.
func (s ManageStore) LedgerPosition(ctx context.Context) (seq int64, database string, now time.Time, err error) {
	err = s.query(ctx, one(&seq, &database, &now), `SELECT coalesce(max(seq), 0), `+databaseIdentity+`, clock_timestamp() FROM aegis.events`)
	return seq, database, now, err
}

// InReviewTx runs a vote, a reconciliation or a checkpoint with its evidence.
func (s ManageStore) InReviewTx(ctx context.Context, fn func(context.Context, ports.ReviewTx) error) error {
	return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, &reviewTx{ledger{tx}, s.known}) })
}

type reviewTx struct {
	ledger
	known int
}

func (t *reviewTx) LockConfig(ctx context.Context) (model.Config, error) {
	return lockConfigShared(ctx, t, t.known)
}

func (t *reviewTx) LockReview(ctx context.Context, id uuid.UUID) (model.Call, ports.Review, error) {
	var call uuid.UUID
	if err := t.QueryRow(ctx, `SELECT call_id FROM aegis.approvals WHERE id = $1`, id).Scan(&call); err != nil {
		return model.Call{}, ports.Review{}, classify(err)
	}
	return lockReview(ctx, t, call)
}

func (t *reviewTx) LockCall(ctx context.Context, id uuid.UUID) (model.Call, error) {
	var c model.Call
	if _, err := t.Exec(ctx, `SELECT 1 FROM aegis.calls WHERE id = $1 FOR UPDATE`, id); err != nil {
		return c, classify(err)
	}
	err := t.QueryRow(ctx, `SELECT `+callColumns+callFrom+`WHERE c.id = $1`, id).Scan(callFields(&c)...)
	return c, classify(err)
}

func (t *reviewTx) Standing(ctx context.Context, person, session uuid.UUID) (bool, []string, error) {
	return standing(ctx, t, person, session)
}

func standing(ctx context.Context, tx pgx.Tx, person, session uuid.UUID) (active bool, roles []string, err error) {
	var p ports.Person
	err = tx.QueryRow(ctx, `SELECT `+personColumns+` FROM aegis.people p WHERE p.id = $1 AND EXISTS (SELECT 1 FROM aegis.sessions s
		WHERE s.id = $2 AND s.person_id = p.id AND s.revoked_at IS NULL AND s.expires_at > clock_timestamp())`, person, session).Scan(personFields(&p)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil
	}
	return p.Active, p.Roles, classify(err)
}

// Vote records the decision on the review first, because the call transition
// requires it. The database starts the time to use an approval.
func (t *reviewTx) Vote(ctx context.Context, r ports.Review, reviewer uuid.UUID, to model.ApprovalState, reason string, callState model.CallState, callReason model.Reason) (bool, error) {
	tag, err := t.Exec(ctx, `UPDATE aegis.approvals SET state = $3, version = version + 1, reviewer_id = $4, vote_reason = $5, voted_at = clock_timestamp(),
			closed_at = CASE WHEN $3 = 'rejected' THEN clock_timestamp() END
		WHERE id = $1 AND state = 'pending' AND version = $2`, r.ID, r.Version, string(to), reviewer, reason)
	if err != nil || tag.RowsAffected() != 1 {
		return false, classify(err)
	}
	tag, err = t.Exec(ctx, `UPDATE aegis.calls SET state = $2, reason = $3, completed_at = CASE WHEN $2 = 'rejected' THEN clock_timestamp() END
		WHERE id = $1 AND state = 'pending'`, r.CallID, string(callState), string(callReason))
	return tag.RowsAffected() == 1, classify(err)
}

func (t *reviewTx) Reconcile(ctx context.Context, call uuid.UUID, reason model.Reason) (bool, error) {
	tag, err := t.Exec(ctx, `UPDATE aegis.calls SET state = 'reconciled', reason = $2, completed_at = clock_timestamp() WHERE id = $1 AND state = 'unknown'`, call, string(reason))
	return tag.RowsAffected() == 1, classify(err)
}

func (t *reviewTx) InsertCheckpoint(ctx context.Context, c ports.Checkpoint) (recorded bool, err error) {
	status := "mismatch"
	if c.Verified {
		status = "verified"
	}
	err = t.QueryRow(ctx, `SELECT aegis.record_checkpoint($1, $2, $3, $4, $5)`, uuid.New(), c.Seq, c.Tag, status, c.Verifier).Scan(&recorded)
	return recorded, classify(err)
}

func (t *reviewTx) Freeze(ctx context.Context, reason string) (bool, error) {
	var changed bool
	err := t.QueryRow(ctx, `SELECT aegis.freeze_dispatch($1)`, reason).Scan(&changed)
	return changed, classify(err)
}
