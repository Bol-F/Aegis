package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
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
	// Lab holds the synthetic records of a demonstration. It is nil for a real
	// installation, whose ledger must not name any of them.
	Lab *SeedLab
	// Policy builds revision 1 once the generated IDs are known. Without a lab
	// there are none.
	Policy func(agent, integration uuid.UUID) (content []byte, digest, id, schema string, rules int, err error)
}

// SeedLab is what the demonstration starts with. Its tokens do not expire.
type SeedLab struct {
	Reader        SeedPerson
	ReaderToken   SeedToken
	Owner         SeedPerson
	AgentSlug     string
	AgentToken    SeedToken
	Integration   string
	Connector     string
	TargetRef     string
	TargetLabel   string
	CatalogDigest string
}

// Seed creates the first configuration in one transaction. A matching repeat
// changes nothing and returns false. Any difference returns ConflictError.
func (s OwnerStore) Seed(ctx context.Context, in Seed, record Append) (created bool, err error) {
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// Serialize concurrent bootstraps, which have no row to lock yet.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(migrationLock)); err != nil {
			return err
		}
		if err := checkSchema(ctx, tx, s.known); err != nil {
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
	var agent, integration uuid.UUID
	if in.Lab != nil {
		agent, integration = uuid.New(), uuid.New()
	}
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
	events := []model.Event{offline(model.KindBootstrapped, map[string]any{"schema_version": version, "audit_key_id": in.AuditKeyID, "binding_key_id": in.BindingKeyID})}
	if in.Lab != nil {
		events = append(events, in.Lab.create(b, agent, integration)...)
	}
	published := offline(model.KindPolicyPublished, map[string]any{"rule_count": rules})
	published.PolicyRevision, published.PolicyDigest = new(1), &digest
	events = append(events, published)
	b.Queue(`INSERT INTO aegis.policies (tenant_id, revision, policy_id, schema, content, digest, rule_count) VALUES (aegis.current_tenant(), 1, $1, $2, $3, $4, $5)`,
		policyID, schema, string(content), digest, rules)
	b.Queue(`INSERT INTO aegis.audit_heads (tenant_id, seq, tag, key_id) VALUES (aegis.current_tenant(), 0, decode(repeat('00', 64), 'hex'), $1)`, in.AuditKeyID)
	b.Queue(`UPDATE aegis.tenants SET active_policy_revision = 1`)
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return err
	}
	for _, e := range events {
		if err := record(ctx, ledger{tx}, e); err != nil {
			return err
		}
	}
	return nil
}

// LabRecords names the records of the lab that still work. An earlier release
// put them into every new installation. Only that first configuration has a
// reader credential, so a customer's own record with such a name is not meant.
func (s OwnerStore) LabRecords(ctx context.Context, people []string, agent string) (found []string, err error) {
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT x.name FROM (
				SELECT 'agent ' || slug AS name FROM aegis.agents WHERE slug = $2 AND status = 'active'
				UNION ALL SELECT 'person ' || slug FROM aegis.people WHERE slug = ANY($1) AND status = 'active'
			) x WHERE EXISTS (SELECT 1 FROM aegis.credentials WHERE principal_type = 'reader') ORDER BY 1`, people, agent)
		if err != nil {
			return err
		}
		found, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return found, err
}

func offline(kind string, summary map[string]any) model.Event {
	return model.Event{ActorType: model.ActorOffline, Kind: kind, SafeSummary: summary}
}

// create queues the records of the lab and returns their events.
func (in *SeedLab) create(b *pgx.Batch, agent, integration uuid.UUID) []model.Event {
	reader, owner := uuid.New(), uuid.New()
	person := func(id uuid.UUID, p SeedPerson) model.Event {
		b.Queue(`INSERT INTO aegis.people (tenant_id, id, slug, display_name) VALUES (aegis.current_tenant(), $1, $2, $3)`, id, p.Slug, p.DisplayName)
		b.Queue(`INSERT INTO aegis.memberships (tenant_id, person_id, role) VALUES (aegis.current_tenant(), $1, $2)`, id, p.Role)
		return offline(model.KindMembershipChanged, map[string]any{"person_id": id.String(), "role": p.Role, "status": "active"})
	}
	events := []model.Event{person(reader, in.Reader), person(owner, in.Owner)}
	b.Queue(`INSERT INTO aegis.agents (tenant_id, id, slug, owner_id) VALUES (aegis.current_tenant(), $1, $2, $3)`, agent, in.AgentSlug, owner)
	b.Queue(`INSERT INTO aegis.credentials (tenant_id, id, principal_type, agent_id, key_id, digest) VALUES (aegis.current_tenant(), $1, 'agent', $2, $3, $4)`,
		uuid.New(), agent, in.AgentToken.KeyID, in.AgentToken.Digest)
	b.Queue(`INSERT INTO aegis.credentials (tenant_id, id, principal_type, person_id, key_id, digest) VALUES (aegis.current_tenant(), $1, 'reader', $2, $3, $4)`,
		uuid.New(), reader, in.ReaderToken.KeyID, in.ReaderToken.Digest)
	b.Queue(`INSERT INTO aegis.integrations (tenant_id, id, slug, active_revision) VALUES (aegis.current_tenant(), $1, $2, 1)`, integration, in.Integration)
	b.Queue(`INSERT INTO aegis.integration_revisions (tenant_id, integration_id, revision, connector, target_ref, target_label, catalog_digest)
		VALUES (aegis.current_tenant(), $1, 1, $2, $3, $4, $5)`, integration, in.Connector, in.TargetRef, in.TargetLabel, in.CatalogDigest)
	created := offline(model.KindAgentCreated, map[string]any{"owner_id": owner.String(), "epoch": 1, "key_id": in.AgentToken.KeyID})
	created.AgentID = &agent
	connected := offline(model.KindIntegrationChanged, map[string]any{"connector": in.Connector, "target_ref": in.TargetRef})
	connected.IntegrationID, connected.IntegrationRevision = &integration, new(1)
	return append(events, created, connected)
}

// compareSeed checks revision 1 and the enrolled digests, not the active
// revisions, so that it still matches after later configuration changes. The
// audit key is the one that signs the next event, because it can be rotated.
func (s OwnerStore) compareSeed(ctx context.Context, tx pgx.Tx, seed Seed) error {
	conflict := func(item string) error { return &ConflictError{Item: item} }
	var tenant, binding, auditKey string
	err := tx.QueryRow(ctx, `SELECT t.slug, t.binding_key_id, h.key_id
		FROM aegis.tenants t JOIN aegis.audit_heads h ON h.tenant_id = t.id`).Scan(&tenant, &binding, &auditKey)
	switch {
	case err != nil:
		return err
	case tenant != seed.TenantSlug:
		return conflict("tenant")
	case binding != seed.BindingKeyID:
		return conflict("action binding key")
	case auditKey != seed.AuditKeyID:
		return conflict("audit signing key")
	case seed.Lab == nil:
		return nil
	}
	in := seed.Lab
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
	_, digest, _, _, _, err := seed.Policy(agent, integration)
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
	TenantSlug   string
	BindingKeyID string
	Policy       model.PolicyRevision
	// FreeLocks counts the advisory lock functions that the management or the
	// export role may call. deploy/postgres/10-roles.sh leaves none.
	FreeLocks int
	// Exposed counts the tables and functions that aegis_owner does not own, that
	// anyone may call or that do not keep tenants apart. A restore without owners
	// or privileges leaves them so.
	Exposed int
}

// ServingState reads the configuration that serve must match.
func (s ManageStore) ServingState(ctx context.Context) (ServingState, error) {
	var out ServingState
	var content string
	err := s.query(ctx, one(&out.TenantSlug, &out.BindingKeyID, &out.Policy.Revision, &out.Policy.Digest, &content, &out.FreeLocks, &out.Exposed), `
		SELECT t.slug, t.binding_key_id, p.revision, p.digest, p.content,
			(SELECT count(*) FROM pg_proc f, pg_roles r WHERE f.pronamespace = 'pg_catalog'::regnamespace AND f.proname ~ '^pg_(try_)?advisory_'
				AND r.rolname IN ('aegis_manage', 'aegis_export') AND has_function_privilege(r.oid, f.oid, 'EXECUTE')),
			(SELECT count(*) FROM pg_proc f WHERE f.pronamespace = 'aegis'::regnamespace AND (pg_get_userbyid(f.proowner) <> 'aegis_owner'
				OR EXISTS (SELECT FROM aclexplode(coalesce(f.proacl, acldefault('f', f.proowner))) a WHERE a.grantee = 0 AND a.privilege_type = 'EXECUTE')))
			+ (SELECT count(*) FROM pg_class r WHERE r.relnamespace = 'aegis'::regnamespace AND r.relkind IN ('r', 'p') AND (pg_get_userbyid(r.relowner) <> 'aegis_owner'
				OR (NOT (r.relrowsecurity AND r.relforcerowsecurity) AND EXISTS (SELECT FROM pg_attribute WHERE attrelid = r.oid AND attname = 'tenant_id' AND NOT attisdropped))))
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
