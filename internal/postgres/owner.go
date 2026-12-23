package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// OwnerStore uses the aegis_owner role. Only one-off commands may open it.
type OwnerStore struct{ *DB }

// Append records an event in the current transaction.
type Append func(ctx context.Context, tx ports.LedgerTx, e model.Event) error

// ConflictError names an existing record that differs from the requested one.
// It never contains the differing values.
type ConflictError struct{ Item string }

func (e *ConflictError) Error() string { return "existing " + e.Item + " differs, nothing was changed" }

// SeedToken is an enrolled opaque credential.
type SeedToken struct {
	KeyID  string
	Digest []byte
}

// SeedPerson is a synthetic person.
type SeedPerson struct{ Slug, DisplayName, Role string }

// Seed is the complete first configuration.
type Seed struct {
	TenantSlug   string
	BindingKeyID string
	AuditKeyID   string
	Reader       SeedPerson
	ReaderToken  SeedToken
	Owner        SeedPerson
	AgentSlug    string
	AgentToken   SeedToken
	// AgentTokenLifetime is zero for a token that does not expire.
	AgentTokenLifetime time.Duration
	Integration        string
	Connector          string
	TargetRef          string
	TargetLabel        string
	CatalogDigest      string
	// Policy builds revision 1 once the generated IDs are known.
	Policy func(agent, integration uuid.UUID) (content []byte, digest, id, schema string, rules int, err error)
}

// Seed creates the first configuration in one transaction. A matching repeat
// changes nothing and returns false. Any difference returns ConflictError.
func (s OwnerStore) Seed(ctx context.Context, in Seed, record Append) (created bool, err error) {
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// Serialize concurrent bootstraps, which have no row to lock yet.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(migrationLock)); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM aegis.tenants)`).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return s.compareSeed(ctx, tx, in)
		}
		created = true
		return s.createSeed(ctx, tx, in, record)
	})
	return created && err == nil, err
}

func (s OwnerStore) createSeed(ctx context.Context, tx pgx.Tx, in Seed, record Append) error {
	reader, owner, agent, integration := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	agentCredential, readerCredential := uuid.New(), uuid.New()
	content, digest, policyID, schema, rules, err := in.Policy(agent, integration)
	if err != nil {
		return err
	}
	var version int
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM aegis.schema_migrations`).Scan(&version); err != nil {
		return err
	}
	b := &pgx.Batch{}
	b.Queue(`INSERT INTO aegis.tenants (id, slug, binding_key_id) VALUES (aegis.current_tenant(), $1, $2)`, in.TenantSlug, in.BindingKeyID)
	person := func(id uuid.UUID, p SeedPerson) {
		b.Queue(`INSERT INTO aegis.people (tenant_id, id, slug, display_name) VALUES (aegis.current_tenant(), $1, $2, $3)`, id, p.Slug, p.DisplayName)
		b.Queue(`INSERT INTO aegis.memberships (tenant_id, person_id, role) VALUES (aegis.current_tenant(), $1, $2)`, id, p.Role)
	}
	person(reader, in.Reader)
	person(owner, in.Owner)
	b.Queue(`INSERT INTO aegis.agents (tenant_id, id, slug, owner_id) VALUES (aegis.current_tenant(), $1, $2, $3)`, agent, in.AgentSlug, owner)
	b.Queue(`INSERT INTO aegis.credentials (tenant_id, id, principal_type, agent_id, key_id, digest, expires_at)
		VALUES (aegis.current_tenant(), $1, 'agent', $2, $3, $4, CASE WHEN $5::bigint > 0 THEN clock_timestamp() + $5::bigint * interval '1 second' END)`,
		agentCredential, agent, in.AgentToken.KeyID, in.AgentToken.Digest, int64(in.AgentTokenLifetime/time.Second))
	b.Queue(`INSERT INTO aegis.credentials (tenant_id, id, principal_type, person_id, key_id, digest) VALUES (aegis.current_tenant(), $1, 'reader', $2, $3, $4)`,
		readerCredential, reader, in.ReaderToken.KeyID, in.ReaderToken.Digest)
	b.Queue(`INSERT INTO aegis.integrations (tenant_id, id, slug, active_revision) VALUES (aegis.current_tenant(), $1, $2, 1)`, integration, in.Integration)
	b.Queue(`INSERT INTO aegis.integration_revisions (tenant_id, integration_id, revision, connector, target_ref, target_label, catalog_digest)
		VALUES (aegis.current_tenant(), $1, 1, $2, $3, $4, $5)`, integration, in.Connector, in.TargetRef, in.TargetLabel, in.CatalogDigest)
	b.Queue(`INSERT INTO aegis.policies (tenant_id, revision, policy_id, schema, content, digest, rule_count) VALUES (aegis.current_tenant(), 1, $1, $2, $3, $4, $5)`,
		policyID, schema, string(content), digest, rules)
	b.Queue(`INSERT INTO aegis.audit_heads (tenant_id, seq, tag, key_id) VALUES (aegis.current_tenant(), 0, decode(repeat('00', 64), 'hex'), $1)`, in.AuditKeyID)
	b.Queue(`UPDATE aegis.tenants SET active_policy_revision = 1`)
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return err
	}
	l := ledger{tx}
	offline := func(kind string, summary map[string]any, more func(*model.Event)) model.Event {
		e := model.Event{ActorType: model.ActorOffline, Kind: kind, SafeSummary: summary}
		if more != nil {
			more(&e)
		}
		return e
	}
	events := []model.Event{
		offline(model.KindBootstrapped, map[string]any{"schema_version": version, "audit_key_id": in.AuditKeyID, "binding_key_id": in.BindingKeyID}, nil),
		offline(model.KindMembershipChanged, map[string]any{"person_id": reader.String(), "role": in.Reader.Role, "status": "active"}, nil),
		offline(model.KindMembershipChanged, map[string]any{"person_id": owner.String(), "role": in.Owner.Role, "status": "active"}, nil),
		offline(model.KindAgentCreated, map[string]any{"owner_id": owner.String(), "epoch": 1, "key_id": in.AgentToken.KeyID}, func(e *model.Event) { e.AgentID = &agent }),
		offline(model.KindIntegrationChanged, map[string]any{"connector": in.Connector, "target_ref": in.TargetRef}, func(e *model.Event) {
			e.IntegrationID, e.IntegrationRevision = &integration, model.Ptr(1)
		}),
		offline(model.KindPolicyPublished, map[string]any{"rule_count": rules}, func(e *model.Event) {
			e.PolicyRevision, e.PolicyDigest = model.Ptr(1), &digest
		}),
	}
	for _, e := range events {
		if err := record(ctx, l, e); err != nil {
			return err
		}
	}
	return nil
}

// compareSeed checks revision 1 and the enrolled digests, not the active
// revisions, so that it still matches after later configuration changes.
func (s OwnerStore) compareSeed(ctx context.Context, tx pgx.Tx, in Seed) error {
	conflict := func(item string) error { return &ConflictError{Item: item} }
	var tenant, binding, auditKey string
	err := tx.QueryRow(ctx, `SELECT t.slug, t.binding_key_id, e.payload -> 'safe_summary' ->> 'audit_key_id'
		FROM aegis.tenants t LEFT JOIN aegis.events e ON e.tenant_id = t.id AND e.seq = 1`).Scan(&tenant, &binding, &auditKey)
	switch {
	case err != nil:
		return err
	case tenant != in.TenantSlug:
		return conflict("tenant")
	case binding != in.BindingKeyID:
		return conflict("action binding key")
	case auditKey != in.AuditKeyID:
		return conflict("audit signing key")
	}
	people := []SeedPerson{in.Reader, in.Owner}
	for _, p := range people {
		var name string
		var roles []string
		err := tx.QueryRow(ctx, `SELECT p.display_name, array(SELECT m.role FROM aegis.memberships m WHERE m.tenant_id = p.tenant_id AND m.person_id = p.id)
			FROM aegis.people p WHERE p.slug = $1`, p.Slug).Scan(&name, &roles)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (name != p.DisplayName || !slices.Contains(roles, p.Role))) {
			return conflict("person " + p.Slug)
		}
		if err != nil {
			return err
		}
	}
	var agent uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM aegis.agents WHERE slug = $1`, in.AgentSlug).Scan(&agent)
	if errors.Is(err, pgx.ErrNoRows) {
		return conflict("agent " + in.AgentSlug)
	}
	if err != nil {
		return err
	}
	for _, c := range []struct {
		name  string
		kind  string
		token SeedToken
	}{{"agent token", "agent", in.AgentToken}, {"reader token", "reader", in.ReaderToken}} {
		var digest []byte
		err := tx.QueryRow(ctx, `SELECT digest FROM aegis.credentials WHERE key_id = $1 AND principal_type = $2`, c.token.KeyID, c.kind).Scan(&digest)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !bytes.Equal(digest, c.token.Digest)) {
			return conflict(c.name)
		}
		if err != nil {
			return err
		}
	}
	var integration uuid.UUID
	var connector, target, label string
	err = tx.QueryRow(ctx, `SELECT i.id, r.connector, r.target_ref, r.target_label FROM aegis.integrations i
		JOIN aegis.integration_revisions r ON r.tenant_id = i.tenant_id AND r.integration_id = i.id AND r.revision = 1
		WHERE i.slug = $1`, in.Integration).Scan(&integration, &connector, &target, &label)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (connector != in.Connector || target != in.TargetRef || label != in.TargetLabel)) {
		return conflict("integration " + in.Integration)
	}
	if err != nil {
		return err
	}
	_, digest, _, _, _, err := in.Policy(agent, integration)
	if err != nil {
		return err
	}
	var stored string
	err = tx.QueryRow(ctx, `SELECT digest FROM aegis.policies WHERE revision = 1`).Scan(&stored)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && stored != digest) {
		return conflict("policy revision 1")
	}
	return err
}

// ServingState is what serve compares with its own configuration at startup.
type ServingState struct {
	TenantSlug    string
	BindingKeyID  string
	SchemaVersion int
	Policy        model.PolicyRevision
	// FreeLocks counts the advisory lock functions that the management or the
	// export role may call. deploy/postgres/10-roles.sh leaves none.
	FreeLocks int
}

// ServingState reads the configuration that serve must match.
func (s ManageStore) ServingState(ctx context.Context) (ServingState, error) {
	var out ServingState
	var content string
	err := s.query(ctx, one(&out.TenantSlug, &out.BindingKeyID, &out.SchemaVersion, &out.Policy.Revision, &out.Policy.Digest, &content, &out.FreeLocks), `
		SELECT t.slug, t.binding_key_id, (SELECT coalesce(max(version), 0) FROM aegis.schema_migrations), p.revision, p.digest, p.content,
			(SELECT count(*) FROM pg_proc f, pg_roles r WHERE f.pronamespace = 'pg_catalog'::regnamespace AND f.proname ~ '^pg_(try_)?advisory_'
				AND r.rolname IN ('aegis_manage', 'aegis_export') AND has_function_privilege(r.oid, f.oid, 'EXECUTE'))
		FROM aegis.tenants t JOIN aegis.policies p ON p.tenant_id = t.id AND p.revision = t.active_policy_revision`)
	out.Policy.Content = []byte(content)
	return out, err
}

// HeadKeyID returns the key that must sign the next event.
func (s ManageStore) HeadKeyID(ctx context.Context) (string, error) {
	var h model.Head
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		h, err = ledger{tx}.LockHead(ctx)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("read the ledger head: %w", err)
	}
	return h.KeyID, nil
}
