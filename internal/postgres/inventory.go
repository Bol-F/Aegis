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

var (
	_ ports.Inventory   = ManageStore{}
	_ ports.ConfigStore = ManageStore{}
)

func list[T any](ctx context.Context, d *DB, fields func(*T) []any, sql string, args ...any) ([]T, error) {
	out := []T{}
	err := d.query(ctx, func(rows pgx.Rows) (err error) {
		out, err = all(rows, fields)
		return err
	}, sql, args...)
	return out, err
}

func all[T any](rows pgx.Rows, fields func(*T) []any) ([]T, error) {
	out := []T{}
	for rows.Next() {
		var v T
		if err := rows.Scan(fields(&v)...); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// listIn reads one list inside a transaction.
func listIn[T any](ctx context.Context, tx pgx.Tx, fields func(*T) []any, sql string, args ...any) ([]T, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return all(rows, fields)
}

const agentSelect = `SELECT a.id, a.slug, a.status = 'active', a.owner_id, p.display_name, a.epoch, a.version, a.created_at,
		(SELECT max(c.created_at) FROM aegis.calls c WHERE c.tenant_id = a.tenant_id AND c.agent_id = a.id)
	FROM aegis.agents a JOIN aegis.people p ON p.tenant_id = a.tenant_id AND p.id = a.owner_id `

func agentFields(a *ports.AgentRecord) []any {
	return []any{&a.ID, &a.Slug, &a.Active, &a.OwnerID, &a.Owner, &a.Epoch, &a.Version, &a.CreatedAt, &a.LastCallAt}
}

// Agents lists agents by name, optionally only those of one owner.
func (s ManageStore) Agents(ctx context.Context, ownedBy *uuid.UUID) ([]ports.AgentRecord, error) {
	agents, err := list(ctx, s.DB, agentFields, agentSelect+`WHERE $1::uuid IS NULL OR a.owner_id = $1 ORDER BY a.slug`, ownedBy)
	if err != nil {
		return nil, err
	}
	return agents, s.attachCredentials(ctx, agents)
}

// Agent returns one agent.
func (s ManageStore) Agent(ctx context.Context, id uuid.UUID) (ports.AgentRecord, error) {
	agents, err := list(ctx, s.DB, agentFields, agentSelect+`WHERE a.id = $1`, id)
	if err != nil {
		return ports.AgentRecord{}, err
	}
	if len(agents) == 0 {
		return ports.AgentRecord{}, ports.ErrNotFound
	}
	return agents[0], s.attachCredentials(ctx, agents)
}

func (s ManageStore) attachCredentials(ctx context.Context, agents []ports.AgentRecord) error {
	ids := make([]string, 0, len(agents))
	at := map[uuid.UUID]*ports.AgentRecord{}
	for i := range agents {
		ids = append(ids, agents[i].ID.String())
		at[agents[i].ID] = &agents[i]
	}
	// Show the current credential and a few earlier ones.
	found, err := list(ctx, s.DB, func(c *ports.CredentialRecord) []any {
		return []any{&c.ID, &c.AgentID, &c.Kind, &c.Hint, &c.ExpiresAt, &c.RenewableUntil, &c.State}
	}, `SELECT id, agent_id, 'mcp_client', client_id, NULL::timestamptz, NULL::timestamptz, status FROM aegis.workload_bindings WHERE agent_id = ANY ($1::text[]::uuid[])
		UNION ALL
		SELECT id, agent_id, 'rest_token', key_id, expires_at, renewable_until, state FROM (
			SELECT c.*, CASE WHEN c.revoked_at IS NOT NULL OR c.epoch <> a.epoch THEN 'revoked'
					WHEN c.expires_at <= clock_timestamp() THEN 'expired' ELSE 'active' END AS state,
				row_number() OVER (PARTITION BY c.agent_id ORDER BY c.created_at DESC) AS position
			FROM aegis.agent_credentials c JOIN aegis.agents a ON a.tenant_id = c.tenant_id AND a.id = c.agent_id
			WHERE c.agent_id = ANY ($1::text[]::uuid[])
		) x WHERE position <= 5`, ids)
	if err != nil {
		return err
	}
	for _, c := range found {
		at[c.AgentID].Credentials = append(at[c.AgentID].Credentials, c)
	}
	return nil
}

// People lists all people with their active roles.
func (s ManageStore) People(ctx context.Context) ([]ports.Person, error) {
	return list(ctx, s.DB, personFields, `SELECT `+personColumns+` FROM aegis.people p ORDER BY p.display_name`)
}

// Integrations lists the active integration revisions.
func (s ManageStore) Integrations(ctx context.Context) ([]ports.IntegrationRecord, error) {
	return list(ctx, s.DB, func(i *ports.IntegrationRecord) []any {
		return []any{&i.ID, &i.Slug, &i.Revision, &i.Connector, &i.TargetRef, &i.TargetLabel, &i.ReadCredential, &i.WriteCredential, &i.CatalogDigest}
	}, `SELECT i.id, i.slug, r.revision, r.connector, r.target_ref, r.target_label, coalesce(r.read_credential, ''), coalesce(r.write_credential, ''), r.catalog_digest
		FROM aegis.integrations i JOIN aegis.integration_revisions r
			ON r.tenant_id = i.tenant_id AND r.integration_id = i.id AND r.revision = i.active_revision
		ORDER BY i.slug`)
}

const policySelect = `SELECT p.revision, p.digest, p.content, p.publisher_id, p.published_at, coalesce(w.display_name, 'Offline setup'), p.rule_count
	FROM aegis.policies p LEFT JOIN aegis.people w ON w.tenant_id = p.tenant_id AND w.id = p.publisher_id `

func policyFields(p *ports.PolicyRecord) []any {
	return []any{&p.Revision, &p.Digest, &p.Content, &p.PublisherID, &p.PublishedAt, &p.Publisher, &p.RuleCount}
}

// Policies lists the newest publications.
func (s ManageStore) Policies(ctx context.Context) (int, []ports.PolicyRecord, error) {
	var active int
	if err := s.query(ctx, one(&active), `SELECT coalesce(active_policy_revision, 0) FROM aegis.tenants`); err != nil {
		return 0, nil, err
	}
	items, err := list(ctx, s.DB, policyFields, policySelect+`ORDER BY p.revision DESC LIMIT 100`)
	return active, items, err
}

// PolicyByRevision returns one publication. Zero means the active one.
func (s ManageStore) PolicyByRevision(ctx context.Context, revision int) (ports.PolicyRecord, error) {
	var p ports.PolicyRecord
	err := s.query(ctx, one(policyFields(&p)...), policySelect+`WHERE p.revision = CASE WHEN $1 = 0 THEN (SELECT active_policy_revision FROM aegis.tenants) ELSE $1 END`, revision)
	return p, err
}

// CallCounts counts calls that have not ended.
func (s ManageStore) CallCounts(ctx context.Context) (map[model.CallState]int, error) {
	out := map[model.CallState]int{}
	err := s.query(ctx, func(rows pgx.Rows) error {
		for rows.Next() {
			var state string
			var n int
			if err := rows.Scan(&state, &n); err != nil {
				return err
			}
			out[model.CallState(state)] = n
		}
		return nil
	}, `SELECT state, count(*) FROM aegis.calls WHERE state IN ('dispatching', 'unknown', 'pending', 'approved') GROUP BY state`)
	return out, err
}

// LedgerEnd returns the newest event's position and time.
func (s ManageStore) LedgerEnd(ctx context.Context) (int64, *string, error) {
	var seq int64
	var at *string
	err := s.query(ctx, one(&seq, &at), `SELECT coalesce(max(seq), 0), (array_agg(at ORDER BY seq DESC))[1] FROM (SELECT seq, at FROM aegis.events ORDER BY seq DESC LIMIT 1) e`)
	return seq, at, err
}

// InConfigTx runs a configuration change with its evidence.
func (s ManageStore) InConfigTx(ctx context.Context, fn func(context.Context, ports.ConfigTx) error) error {
	return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, &configTx{ledger{tx}, s.known}) })
}

type configTx struct {
	ledger
	known int
}

func (t *configTx) LockConfig(ctx context.Context) (model.Config, error) {
	var c model.Config
	var active *int
	err := t.QueryRow(ctx, `SELECT generation, active_policy_revision, binding_key_id, database_time FROM aegis.lock_config_exclusive()`).
		Scan(&c.Generation, &active, &c.BindingKeyID, &c.DatabaseTime)
	if active != nil {
		c.ActiveRevision = *active
	}
	if err == nil {
		err = checkSchema(ctx, t, t.known)
	}
	return c, classify(err)
}

func (t *configTx) Standing(ctx context.Context, person, session uuid.UUID) (bool, []string, error) {
	return standing(ctx, t, person, session)
}

func (t *configTx) AgentVersion(ctx context.Context, id uuid.UUID) (ports.Agent, int, error) {
	a := ports.Agent{ID: id}
	var version int
	err := t.QueryRow(ctx, `SELECT slug, owner_id, status = 'active', epoch, version FROM aegis.agents WHERE id = $1`, id).
		Scan(&a.Slug, &a.OwnerID, &a.Active, &a.Epoch, &version)
	return a, version, classify(err)
}

func (t *configTx) InsertAgent(ctx context.Context, id uuid.UUID, slug string, owner uuid.UUID) error {
	_, err := t.Exec(ctx, `INSERT INTO aegis.agents (tenant_id, id, slug, owner_id) VALUES (aegis.current_tenant(), $1, $2, $3)`, id, slug, owner)
	return classify(err)
}

func (t *configTx) UpdateAgent(ctx context.Context, a ports.Agent) error {
	tag, err := t.Exec(ctx, `UPDATE aegis.agents SET status = CASE WHEN $2 THEN 'active' ELSE 'disabled' END, owner_id = $3, epoch = $4, version = version + 1 WHERE id = $1`,
		a.ID, a.Active, a.OwnerID, a.Epoch)
	if err == nil && tag.RowsAffected() != 1 {
		return ports.ErrNotFound
	}
	return classify(err)
}

func (t *configTx) InsertAgentCredential(ctx context.Context, id, agent uuid.UUID, epoch int, keyID string, digest []byte, lifetime, renewable time.Duration) (time.Time, error) {
	// RETURNING would need read access to the credential row, which this role
	// does not have. Ask for the time first instead.
	var expires time.Time
	var until *time.Time
	var again *time.Duration
	if renewable > 0 {
		again = &lifetime
	}
	if err := t.QueryRow(ctx, `SELECT n.now + $1::interval, CASE WHEN $2::interval > interval '0' THEN n.now + $2::interval END FROM (SELECT clock_timestamp() AS now) n`, lifetime, renewable).Scan(&expires, &until); err != nil {
		return expires, classify(err)
	}
	_, err := t.Exec(ctx, `INSERT INTO aegis.credentials (tenant_id, id, principal_type, agent_id, key_id, digest, epoch, expires_at, renewable_until, lifetime)
		VALUES (aegis.current_tenant(), $1, 'agent', $2, $3, $4, $5, $6, $7, $8)`, id, agent, keyID, digest, epoch, expires, until, again)
	return expires, classify(err)
}

func (t *configTx) ActivePerson(ctx context.Context, id uuid.UUID) (bool, error) {
	var active bool
	err := t.QueryRow(ctx, `SELECT status = 'active' FROM aegis.people WHERE id = $1`, id).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return active, classify(err)
}

func (t *configTx) References(ctx context.Context) (agents, integrations []uuid.UUID, err error) {
	read := func(sql string) ([]uuid.UUID, error) {
		rows, err := t.Query(ctx, sql)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	}
	if agents, err = read(`SELECT id FROM aegis.agents`); err != nil {
		return nil, nil, classify(err)
	}
	integrations, err = read(`SELECT id FROM aegis.integrations`)
	return agents, integrations, classify(err)
}

func (t *configTx) InsertPolicy(ctx context.Context, p model.PolicyRevision, id, schema string, rules int) error {
	_, err := t.Exec(ctx, `INSERT INTO aegis.policies (tenant_id, revision, policy_id, schema, content, digest, rule_count, publisher_id)
		VALUES (aegis.current_tenant(), $1, $2, $3, $4, $5, $6, $7)`, p.Revision, id, schema, string(p.Content), p.Digest, rules, p.PublisherID)
	if err != nil {
		return classify(err)
	}
	_, err = t.Exec(ctx, `SELECT aegis.activate_policy($1)`, p.Revision)
	return classify(err)
}
