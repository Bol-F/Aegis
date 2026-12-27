package postgres

import (
	"context"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/ports"
)

var _ ports.Outbox = EnforceStore{}

// InsertNotice puts a review into the outbox. It shares the transaction of the
// review, so there is never one without the other.
func (t *enforceTx) InsertNotice(ctx context.Context, approval uuid.UUID) error {
	_, err := t.Exec(ctx, `INSERT INTO aegis.notifications (tenant_id, approval_id) VALUES (aegis.current_tenant(), $1)`, approval)
	return classify(err)
}

// EndNotices implements ports.Outbox.
func (s EnforceStore) EndNotices(ctx context.Context) ([]uuid.UUID, error) {
	var missed []uuid.UUID
	err := s.query(ctx, func(rows pgx.Rows) error {
		for rows.Next() {
			var id uuid.UUID
			var ranOut bool
			if err := rows.Scan(&id, &ranOut); err != nil {
				return err
			}
			if ranOut {
				missed = append(missed, id)
			}
		}
		return rows.Err()
	}, `UPDATE aegis.notifications n SET state = 'dropped', closed_at = clock_timestamp()
		FROM aegis.approvals a
		WHERE n.state = 'waiting' AND a.tenant_id = n.tenant_id AND a.id = n.approval_id AND (a.state <> 'pending' OR a.expires_at <= clock_timestamp())
		RETURNING n.approval_id, a.reviewer_id IS NULL AND a.state IN ('pending', 'expired')`)
	return missed, err
}

// NextNotice implements ports.Outbox.
func (s EnforceStore) NextNotice(ctx context.Context, lease time.Duration) (ports.Notice, error) {
	var n ports.Notice
	err := s.query(ctx, one(&n.Approval, &n.Attempts, &n.Agent, &n.Integration, &n.Tool, &n.Resource, &n.ExpiresAt, &n.Left), `
		WITH due AS (
			SELECT n.tenant_id, n.approval_id FROM aegis.notifications n JOIN aegis.approvals a ON a.tenant_id = n.tenant_id AND a.id = n.approval_id
			WHERE n.state = 'waiting' AND n.next_attempt_at <= clock_timestamp() AND a.state = 'pending' AND a.expires_at > clock_timestamp()
			ORDER BY a.expires_at LIMIT 1 FOR UPDATE OF n SKIP LOCKED
		), taken AS (
			UPDATE aegis.notifications n SET attempts = n.attempts + 1, next_attempt_at = clock_timestamp() + $1::interval
			FROM due WHERE n.tenant_id = due.tenant_id AND n.approval_id = due.approval_id
			RETURNING n.tenant_id, n.approval_id, n.attempts
		)
		SELECT t.approval_id, t.attempts, g.slug, i.slug, c.tool, c.resource, a.expires_at, a.expires_at - clock_timestamp()
		FROM taken t JOIN aegis.approvals a ON a.tenant_id = t.tenant_id AND a.id = t.approval_id
			JOIN aegis.calls c ON c.tenant_id = a.tenant_id AND c.id = a.call_id
			JOIN aegis.agents g ON g.tenant_id = c.tenant_id AND g.id = c.agent_id
			JOIN aegis.integrations i ON i.tenant_id = c.tenant_id AND i.id = c.integration_id`, lease)
	return n, err
}

// NoticeSent implements ports.Outbox.
func (s EnforceStore) NoticeSent(ctx context.Context, approval uuid.UUID) error {
	return s.query(ctx, nothing, `UPDATE aegis.notifications SET state = 'sent', closed_at = clock_timestamp() WHERE approval_id = $1 AND state = 'waiting'`, approval)
}

// NoticeFailed implements ports.Outbox.
func (s EnforceStore) NoticeFailed(ctx context.Context, approval uuid.UUID, pause time.Duration) error {
	return s.query(ctx, nothing, `UPDATE aegis.notifications SET next_attempt_at = clock_timestamp() + $2::interval WHERE approval_id = $1 AND state = 'waiting'`, approval, pause)
}

func nothing(rows pgx.Rows) error { return rows.Err() }
