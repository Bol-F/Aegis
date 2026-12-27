package postgres

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math"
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
	return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, &enforceTx{ledger{tx}, s.known}) })
}

type enforceTx struct {
	ledger
	known int
}

func (t *enforceTx) LockConfig(ctx context.Context) (model.Config, error) {
	return lockConfigShared(ctx, t, t.known)
}

// databaseIdentity changes when the database is restarted, replaced or
// restored, or when its events are loaded again.
const databaseIdentity = `concat_ws('/', extract(epoch FROM pg_postmaster_start_time()), (SELECT oid FROM pg_database WHERE datname = current_database()), pg_relation_filenode(to_regclass('aegis.events')))`

// lockConfigShared also refuses a schema that does not fit this binary. That is
// a statement of its own, because only a later statement sees what was
// committed while this one waited for the lock.
func lockConfigShared(ctx context.Context, tx pgx.Tx, known int) (model.Config, error) {
	var c model.Config
	var active *int
	var seq *int64
	var have, least int
	b := &pgx.Batch{}
	b.Queue(`SELECT generation, active_policy_revision, binding_key_id, database_time, frozen_at, checkpoint_seq, checkpoint_at, ` + databaseIdentity + ` FROM aegis.lock_config_shared()`).
		QueryRow(func(row pgx.Row) error {
			return row.Scan(&c.Generation, &active, &c.BindingKeyID, &c.DatabaseTime, &c.FrozenAt, &seq, &c.CheckpointAt, &c.Database)
		})
	b.Queue(`SELECT `+schemaState, known).QueryRow(func(row pgx.Row) error { return row.Scan(&have, &least) })
	err := tx.SendBatch(ctx, b).Close()
	if err == nil {
		err = unusable(Supports(known, have, least))
	}
	c.At = c.DatabaseTime
	if active != nil {
		c.ActiveRevision = *active
	}
	if seq != nil {
		c.CheckpointSeq = *seq
	}
	return c, classify(err)
}

func (t *enforceTx) Agent(ctx context.Context, id uuid.UUID) (ports.Agent, error) {
	a := ports.Agent{ID: id}
	err := t.QueryRow(ctx, `SELECT slug, owner_id, status = 'active', epoch FROM aegis.agents WHERE id = $1`, id).
		Scan(&a.Slug, &a.OwnerID, &a.Active, &a.Epoch)
	return a, classify(err)
}

// CredentialUsable covers local tokens and workload bindings. The caller also
// compares the agent's epoch, which every rotation advances.
func (t *enforceTx) CredentialUsable(ctx context.Context, id, agentID uuid.UUID) (bool, error) {
	var ok bool
	err := t.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM aegis.credentials c JOIN aegis.agents a ON a.tenant_id = c.tenant_id AND a.id = c.agent_id
				WHERE c.id = $1 AND c.agent_id = $2 AND c.revoked_at IS NULL AND c.epoch = a.epoch AND (c.expires_at IS NULL OR c.expires_at > clock_timestamp()))
			OR EXISTS (SELECT 1 FROM aegis.workload_bindings WHERE id = $1 AND agent_id = $2 AND status = 'active')`, id, agentID).Scan(&ok)
	return ok, classify(err)
}

func (t *enforceTx) RenewCredential(ctx context.Context, old, id uuid.UUID, keyID string, digest []byte) (expires, until time.Time, err error) {
	var end, last *time.Time
	err = t.QueryRow(ctx, `SELECT expires_at, renewable_until FROM aegis.renew_credential($1, $2, $3, $4)`, old, id, keyID, digest).Scan(&end, &last)
	if err != nil {
		return expires, until, classify(err)
	}
	if end == nil || last == nil {
		return expires, until, ports.ErrTooSoon
	}
	return *end, *last, nil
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

const callColumns = `c.id, c.agent_id, coalesce(c.credential_id, c.workload_id), c.credential_epoch,
	c.retry_digest, c.fingerprint, c.binding_key_id, c.tool, c.effect, c.resource, c.safe_summary, c.integration_id, i.slug,
	c.integration_revision, c.policy_revision, c.policy_digest, c.generation, c.state, c.decision, c.reason, c.matched_rules, c.request_id,
	c.created_at, c.dispatched_at, c.completed_at, c.receipt_ref, ap.id, ap.expires_at,
	coalesce(c.state IN ('pending', 'approved') AND ap.expires_at <= clock_timestamp(), false)`

const callFrom = ` FROM aegis.calls c JOIN aegis.integrations i ON i.tenant_id = c.tenant_id AND i.id = c.integration_id
	LEFT JOIN aegis.approvals ap ON ap.tenant_id = c.tenant_id AND ap.call_id = c.id `

func callFields(c *model.Call) []any {
	return []any{&c.ID, &c.AgentID, &c.CredentialID, &c.CredentialEpoch, &c.RetryDigest, &c.Fingerprint, &c.BindingKeyID,
		&c.Tool, &c.Effect, &c.Resource, (*summaryColumn)(&c.Summary), &c.IntegrationID, &c.IntegrationSlug, &c.IntegrationRevision,
		&c.PolicyRevision, &c.PolicyDigest, &c.Generation, &c.State, &c.Decision, &c.Reason, &c.MatchedRules, &c.RequestID,
		&c.CreatedAt, &c.DispatchedAt, &c.CompletedAt, &c.ReceiptRef, &c.ApprovalID, &c.ApprovalExpiresAt, &c.Overdue}
}

func (t *enforceTx) CallByRetryKey(ctx context.Context, agentID uuid.UUID, digest []byte) (model.Call, error) {
	var c model.Call
	err := t.QueryRow(ctx, `SELECT `+callColumns+callFrom+`WHERE c.agent_id = $1 AND c.retry_digest = $2`, agentID, digest).Scan(callFields(&c)...)
	return c, classify(err)
}

func (t *enforceTx) InsertCall(ctx context.Context, c model.Call) (bool, *time.Time, error) {
	var dispatched *time.Time
	err := t.QueryRow(ctx, `
		INSERT INTO aegis.calls (tenant_id, id, agent_id, credential_id, workload_id, credential_epoch, retry_digest, fingerprint, binding_key_id,
			tool, effect, resource, safe_summary, integration_id, integration_revision, policy_revision, policy_digest, generation,
			state, decision, reason, matched_rules, request_id, completed_at, dispatched_at)
		VALUES (aegis.current_tenant(), $1, $2, (SELECT id FROM aegis.credentials WHERE id = $3), (SELECT id FROM aegis.workload_bindings WHERE id = $3), $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21,
			CASE WHEN $17 = 'denied' THEN clock_timestamp() END, CASE WHEN $17 = 'dispatching' THEN clock_timestamp() END)
		ON CONFLICT (tenant_id, agent_id, retry_digest) DO NOTHING RETURNING dispatched_at`,
		c.ID, c.AgentID, c.CredentialID, c.CredentialEpoch, c.RetryDigest, c.Fingerprint, c.BindingKeyID,
		c.Tool, string(c.Effect), c.Resource, c.Summary, c.IntegrationID, c.IntegrationRevision, c.PolicyRevision, c.PolicyDigest,
		c.Generation, string(c.State), string(c.Decision), string(c.Reason), c.MatchedRules, c.RequestID).Scan(&dispatched)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil
	}
	return err == nil, dispatched, classify(err)
}

// Transition is a compare-and-set on the call state. An unknown outcome leaves
// the call incomplete.
func (t *enforceTx) Transition(ctx context.Context, id uuid.UUID, from, to model.CallState, reason model.Reason, receipt *string) (bool, error) {
	tag, err := t.Exec(ctx, `
		UPDATE aegis.calls SET state = $3, reason = $4, receipt_ref = coalesce($5, receipt_ref),
			completed_at = CASE WHEN $3 <> 'unknown' THEN clock_timestamp() END
		WHERE id = $1 AND state = $2`, id, string(from), string(to), string(reason), receipt)
	return tag.RowsAffected() == 1, classify(err)
}

// Reserve turns the decision into a permit.
func (t *enforceTx) Reserve(ctx context.Context, id uuid.UUID, reason model.Reason) (*time.Time, error) {
	var dispatched *time.Time
	err := t.QueryRow(ctx, `
		UPDATE aegis.calls SET state = 'dispatching', reason = $2, decision = 'allow', dispatched_at = clock_timestamp()
		WHERE id = $1 AND state = 'approved' RETURNING dispatched_at`, id, string(reason)).Scan(&dispatched)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return dispatched, classify(err)
}

func (t *enforceTx) Withdraw(ctx context.Context, id uuid.UUID, dispatched time.Time, reason model.Reason) (bool, error) {
	// The transaction of the reservation may still be open. The next statement
	// then sees how it ended.
	if _, err := t.Exec(ctx, `SELECT 1 FROM aegis.calls WHERE id = $1 FOR UPDATE`, id); err != nil {
		return false, classify(err)
	}
	tag, err := t.Exec(ctx, `
		UPDATE aegis.calls SET state = 'failed', reason = $3, completed_at = clock_timestamp()
		WHERE id = $1 AND state = 'dispatching' AND dispatched_at = $2`, id, dispatched, string(reason))
	return tag.RowsAffected() == 1, classify(err)
}

func (t *enforceTx) OpenWork(ctx context.Context, integration uuid.UUID, resource string, agent uuid.UUID) (ports.OpenWork, error) {
	var w ports.OpenWork
	if err := t.alone(ctx, agent); err != nil {
		return w, err
	}
	err := t.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM aegis.calls WHERE integration_id = $1 AND resource = $2 AND effect = 'write' AND state IN ('dispatching', 'unknown')),
		(SELECT id FROM aegis.calls WHERE integration_id = $1 AND resource = $2 AND state IN ('pending', 'approved')),
		(SELECT count(*) FROM aegis.calls c JOIN aegis.approvals a ON a.tenant_id = c.tenant_id AND a.call_id = c.id
			WHERE c.agent_id = $3 AND c.state IN ('pending', 'approved') AND a.expires_at > clock_timestamp())`,
		integration, resource, agent).Scan(&w.Write, &w.Review, &w.Reviews)
	return w, classify(err)
}

// alone makes parallel requests of one agent count one after another. The key is
// taken after the configuration and before any call, like everywhere.
func (t *enforceTx) alone(ctx context.Context, agent uuid.UUID) error {
	_, err := t.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aegis.reviews:' || $1::text, 0))`, agent)
	return classify(err)
}

// taken selects the calls that take a place in a limit: whatever was not denied,
// whether it succeeded or not. A review that the configuration ended does not
// count, because the agent has to ask again.
const taken = `decision <> 'deny' AND state <> 'invalidated'`

func (t *enforceTx) Used(ctx context.Context, agent, integration uuid.UUID, tool string, most map[model.Window]int) (map[model.Window]int, error) {
	if err := t.alone(ctx, agent); err != nil {
		return nil, err
	}
	out := make(map[model.Window]int, len(most))
	for w, n := range most {
		var used int
		// The statement time is after the lock and, unlike the clock, lets the
		// index find the window.
		if err := t.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM aegis.calls
			WHERE agent_id = $1 AND integration_id = $2 AND tool = $3 AND `+taken+` AND created_at > statement_timestamp() - $4::interval
			LIMIT $5) c`, agent, integration, tool, w.Length(), n).Scan(&used); err != nil {
			return nil, classify(err)
		}
		out[w] = used
	}
	return out, nil
}

func (t *enforceTx) InsertReview(ctx context.Context, id, call, owner uuid.UUID, binding []byte, decide, use time.Duration) (time.Time, error) {
	var expires time.Time
	err := t.QueryRow(ctx, `INSERT INTO aegis.approvals (tenant_id, id, call_id, owner_id, binding, created_at, expires_at, use_for)
		SELECT aegis.current_tenant(), $1, $2, $3, $4, n.now, n.now + $5::interval, $6::interval FROM (SELECT clock_timestamp() AS now) n
		RETURNING expires_at`, id, call, owner, binding, decide, use).Scan(&expires)
	return expires, classify(err)
}

func (t *enforceTx) LockReview(ctx context.Context, call uuid.UUID) (model.Call, ports.Review, error) {
	return lockReview(ctx, t, call)
}

func (t *enforceTx) EndReview(ctx context.Context, r ports.Review, to model.ApprovalState) (bool, error) {
	tag, err := t.Exec(ctx, `UPDATE aegis.approvals SET state = $4, version = version + 1, closed_at = clock_timestamp()
		WHERE id = $1 AND state = $2 AND version = $3`, r.ID, string(r.State), r.Version, string(to))
	return tag.RowsAffected() == 1, classify(err)
}

func (t *enforceTx) Standing(ctx context.Context, person uuid.UUID) (active bool, roles []string, err error) {
	err = t.QueryRow(ctx, `SELECT active, roles FROM aegis.reviewer_standing($1)`, person).Scan(&active, &roles)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil
	}
	return active, roles, classify(err)
}

// CallForAgent returns a call only to the agent that made it.
func (s EnforceStore) CallForAgent(ctx context.Context, agentID, callID uuid.UUID) (model.Call, error) {
	var c model.Call
	err := s.query(ctx, one(callFields(&c)...), `SELECT `+callColumns+callFrom+`WHERE c.id = $1 AND c.agent_id = $2`, callID, agentID)
	return c, err
}

// WorkloadBinding finds the agent of an OAuth client.
func (s EnforceStore) WorkloadBinding(ctx context.Context, issuer, clientID string) (ports.WorkloadBinding, error) {
	var b ports.WorkloadBinding
	err := s.query(ctx, one(&b.ID, &b.AgentID, &b.AgentSlug, &b.Active, &b.Epoch, &b.NotBefore, &b.Revoked), `
		SELECT b.id, b.agent_id, a.slug, a.status = 'active', a.epoch, b.not_before, b.status <> 'active'
		FROM aegis.workload_bindings b JOIN aegis.agents a ON a.tenant_id = b.tenant_id AND a.id = b.agent_id
		WHERE b.issuer = $1 AND b.client_id = $2`, issuer, clientID)
	return b, err
}

// StaleDispatches lists reservations without a recorded outcome.
func (s EnforceStore) StaleDispatches(ctx context.Context, age time.Duration, limit int) ([]model.Call, error) {
	return s.callList(ctx, `SELECT `+callColumns+callFrom+`
		WHERE c.state = 'dispatching' AND c.dispatched_at < clock_timestamp() - $1::interval ORDER BY c.dispatched_at LIMIT $2`, age, limit)
}

// OpenReviews lists open reviews, soonest deadline first.
func (s EnforceStore) OpenReviews(ctx context.Context, limit int) ([]ports.Review, error) {
	return list(ctx, s.DB, reviewFields, `SELECT `+reviewColumns+reviewFrom+`WHERE ap.state IN ('pending', 'approved') ORDER BY ap.expires_at LIMIT $1`, limit)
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

// summaryColumn reads a safe summary. Integers stay integers, because the
// ledger accepts no floating-point value.
type summaryColumn map[string]any

// Scan implements sql.Scanner.
func (s *summaryColumn) Scan(src any) error {
	var data []byte
	switch v := src.(type) {
	case string:
		data = []byte(v)
	case []byte:
		data = v
	default:
		return fmt.Errorf("a summary has type %T", src)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	*s = wholeNumbers(m)
	return nil
}

func wholeNumbers(m map[string]any) map[string]any {
	for name, v := range m {
		if n, ok := v.(float64); ok && n == math.Trunc(n) && math.Abs(n) <= 1<<53 {
			m[name] = int64(n)
		}
	}
	return m
}
