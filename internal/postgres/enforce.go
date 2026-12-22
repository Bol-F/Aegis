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

// EnforceStore uses the aegis_enforce role.
type EnforceStore struct{ *DB }

var _ ports.EnforceStore = EnforceStore{}

// AgentCredential finds an agent token by its public key ID.
func (s EnforceStore) AgentCredential(ctx context.Context, keyID string) (ports.AgentCredential, error) {
	var c ports.AgentCredential
	err := s.query(ctx, one(&c.ID, &c.AgentID, &c.AgentSlug, &c.Active, &c.Digest, &c.Epoch, &c.ExpiresAt, &c.Revoked), `
		SELECT c.id, c.agent_id, a.slug, a.status = 'active', c.digest, c.epoch, c.expires_at, c.revoked_at IS NOT NULL OR c.epoch <> a.epoch
		FROM aegis.credentials c JOIN aegis.agents a ON a.tenant_id = c.tenant_id AND a.id = c.agent_id
		WHERE c.key_id = $1`, keyID)
	return c, err
}

// InTx runs an admission transaction.
func (s EnforceStore) InTx(ctx context.Context, fn func(context.Context, ports.EnforceTx) error) error {
	return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, &enforceTx{ledger{tx}}) })
}

type enforceTx struct{ ledger }

func (t *enforceTx) LockConfig(ctx context.Context) (model.Config, error) {
	var c model.Config
	var active *int
	err := t.QueryRow(ctx, `SELECT generation, active_policy_revision, binding_key_id, database_time FROM aegis.lock_config_shared()`).
		Scan(&c.Generation, &active, &c.BindingKeyID, &c.DatabaseTime)
	if active != nil {
		c.ActiveRevision = *active
	}
	return c, classify(err)
}

func (t *enforceTx) Agent(ctx context.Context, id uuid.UUID) (ports.Agent, error) {
	a := ports.Agent{ID: id}
	err := t.QueryRow(ctx, `SELECT slug, owner_id, status = 'active', epoch FROM aegis.agents WHERE id = $1`, id).
		Scan(&a.Slug, &a.OwnerID, &a.Active, &a.Epoch)
	return a, classify(err)
}

func (t *enforceTx) CredentialUsable(ctx context.Context, id uuid.UUID) (bool, error) {
	var ok bool
	err := t.QueryRow(ctx, `
		SELECT c.revoked_at IS NULL AND c.epoch = a.epoch AND (c.expires_at IS NULL OR c.expires_at > clock_timestamp())
		FROM aegis.credentials c JOIN aegis.agents a ON a.tenant_id = c.tenant_id AND a.id = c.agent_id
		WHERE c.id = $1`, id).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return ok, classify(err)
}

func (t *enforceTx) Integration(ctx context.Context, slug string) (ports.Integration, error) {
	i := ports.Integration{Slug: slug}
	var read, write *string
	err := t.QueryRow(ctx, `
		SELECT i.id, r.revision, r.connector, r.target_ref, r.read_credential, r.write_credential, r.catalog_digest
		FROM aegis.integrations i
		JOIN aegis.integration_revisions r ON r.tenant_id = i.tenant_id AND r.integration_id = i.id AND r.revision = i.active_revision
		WHERE i.slug = $1`, slug).Scan(&i.ID, &i.Revision, &i.Connector, &i.TargetRef, &read, &write, &i.CatalogDigest)
	if read != nil {
		i.ReadCredential = *read
	}
	if write != nil {
		i.WriteCredential = *write
	}
	return i, classify(err)
}

func (t *enforceTx) Policy(ctx context.Context, revision int) (model.PolicyRevision, error) {
	p := model.PolicyRevision{Revision: revision}
	var content string
	err := t.QueryRow(ctx, `SELECT digest, content, publisher_id, published_at FROM aegis.policies WHERE revision = $1`, revision).
		Scan(&p.Digest, &content, &p.PublisherID, &p.PublishedAt)
	p.Content = []byte(content)
	return p, classify(err)
}

const callColumns = `c.id, c.agent_id, coalesce(c.credential_id, '00000000-0000-0000-0000-000000000000'::uuid), c.credential_epoch,
	c.retry_digest, c.fingerprint, c.binding_key_id, c.tool, c.effect, c.resource, c.safe_summary, c.integration_id, i.slug,
	c.integration_revision, c.policy_revision, c.policy_digest, c.generation, c.state, c.decision, c.reason, c.matched_rules, c.request_id,
	c.created_at, c.dispatched_at, c.completed_at, c.receipt_ref`

const callFrom = ` FROM aegis.calls c JOIN aegis.integrations i ON i.tenant_id = c.tenant_id AND i.id = c.integration_id `

func callFields(c *model.Call) []any {
	return []any{&c.ID, &c.AgentID, &c.CredentialID, &c.CredentialEpoch, &c.RetryDigest, &c.Fingerprint, &c.BindingKeyID,
		&c.Tool, &c.Effect, &c.Resource, &c.Summary, &c.IntegrationID, &c.IntegrationSlug, &c.IntegrationRevision,
		&c.PolicyRevision, &c.PolicyDigest, &c.Generation, &c.State, &c.Decision, &c.Reason, &c.MatchedRules, &c.RequestID,
		&c.CreatedAt, &c.DispatchedAt, &c.CompletedAt, &c.ReceiptRef}
}

func (t *enforceTx) CallByRetryKey(ctx context.Context, agentID uuid.UUID, digest []byte) (model.Call, error) {
	var c model.Call
	err := t.QueryRow(ctx, `SELECT `+callColumns+callFrom+`WHERE c.agent_id = $1 AND c.retry_digest = $2`, agentID, digest).Scan(callFields(&c)...)
	return c, classify(err)
}

func (t *enforceTx) InsertCall(ctx context.Context, c model.Call) (bool, error) {
	tag, err := t.Exec(ctx, `
		INSERT INTO aegis.calls (tenant_id, id, agent_id, credential_id, credential_epoch, retry_digest, fingerprint, binding_key_id,
			tool, effect, resource, safe_summary, integration_id, integration_revision, policy_revision, policy_digest, generation,
			state, decision, reason, matched_rules, request_id, completed_at, dispatched_at)
		VALUES (aegis.current_tenant(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21,
			CASE WHEN $17 = 'denied' THEN clock_timestamp() END, CASE WHEN $17 = 'dispatching' THEN clock_timestamp() END)
		ON CONFLICT (tenant_id, agent_id, retry_digest) DO NOTHING`,
		c.ID, c.AgentID, nullUUID(c.CredentialID), c.CredentialEpoch, c.RetryDigest, c.Fingerprint, c.BindingKeyID,
		c.Tool, string(c.Effect), c.Resource, c.Summary, c.IntegrationID, c.IntegrationRevision, c.PolicyRevision, c.PolicyDigest,
		c.Generation, string(c.State), string(c.Decision), string(c.Reason), c.MatchedRules, c.RequestID)
	return tag.RowsAffected() == 1, classify(err)
}

// Transition is a compare-and-set on the call state.
func (t *enforceTx) Transition(ctx context.Context, id uuid.UUID, from, to model.CallState, reason model.Reason, receipt *string) (bool, error) {
	tag, err := t.Exec(ctx, `
		UPDATE aegis.calls SET state = $3, reason = $4, receipt_ref = coalesce($5, receipt_ref), completed_at = clock_timestamp()
		WHERE id = $1 AND state = $2`, id, string(from), string(to), string(reason), receipt)
	return tag.RowsAffected() == 1, classify(err)
}

// CallForAgent returns a call only to the agent that made it.
func (s EnforceStore) CallForAgent(ctx context.Context, agentID, callID uuid.UUID) (model.Call, error) {
	var c model.Call
	err := s.query(ctx, one(callFields(&c)...), `SELECT `+callColumns+callFrom+`WHERE c.id = $1 AND c.agent_id = $2`, callID, agentID)
	return c, err
}

// StaleDispatches lists reservations without a recorded outcome.
func (s EnforceStore) StaleDispatches(ctx context.Context, age time.Duration, limit int) ([]model.Call, error) {
	return s.callList(ctx, `SELECT `+callColumns+callFrom+`
		WHERE c.state = 'dispatching' AND c.dispatched_at < clock_timestamp() - $1::interval ORDER BY c.dispatched_at LIMIT $2`, age, limit)
}

func (s EnforceStore) callList(ctx context.Context, sql string, args ...any) ([]model.Call, error) {
	var out []model.Call
	err := s.query(ctx, func(rows pgx.Rows) error {
		for rows.Next() {
			var c model.Call
			if err := rows.Scan(callFields(&c)...); err != nil {
				return err
			}
			out = append(out, c)
		}
		return nil
	}, sql, args...)
	return out, err
}

func nullUUID(u uuid.UUID) *uuid.UUID {
	if u == uuid.Nil() {
		return nil
	}
	return &u
}
