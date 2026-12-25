package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Changes is a desired state for the records that only an offline operator
// may change. Records that are not named stay as they are.
type Changes struct {
	People       []PersonState
	Integrations []IntegrationState
	Workloads    []WorkloadState
	// Identify turns a sign-in identity into a value that proves a change but
	// does not reveal the identity. It uses the key that BindingKeyID names.
	Identify     func(issuer, subject string) string
	BindingKeyID string
}

// WorkloadState is the desired state of one OAuth client.
type WorkloadState struct {
	Issuer, ClientID string
	// Agent is the slug of the agent that the client acts as.
	Agent  string
	Active bool
}

// PersonState is the complete desired state of one person.
type PersonState struct {
	Slug, DisplayName string
	Issuer, Subject   string
	Active            bool
	Roles             []string
}

// IntegrationState is the desired active revision of one integration.
type IntegrationState struct {
	Slug, Connector, TargetRef, TargetLabel string
	ReadCredential, WriteCredential         string
	CatalogDigest                           string
	// NoTools marks a connector that offers nothing.
	NoTools bool
}

// Apply brings the named records to the desired state in one transaction. It
// returns a short description of each change and records each one.
func (s OwnerStore) Apply(ctx context.Context, in Changes, record Append) ([]string, error) {
	var done []string
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockConfiguration(ctx, tx, s.known); err != nil {
			return err
		}
		// Digests under another key could never be compared with earlier ones.
		var binding string
		if err := tx.QueryRow(ctx, `SELECT binding_key_id FROM aegis.tenants`).Scan(&binding); err != nil {
			return err
		}
		if binding != in.BindingKeyID {
			return errors.New("the action binding key is not the key of this installation")
		}
		a := applier{tx: tx, identify: in.Identify, record: func(e model.Event) error {
			e.ActorType = model.ActorOffline
			return record(ctx, ledger{tx}, e)
		}}
		for _, p := range in.People {
			if err := a.person(ctx, p); err != nil {
				return fmt.Errorf("person %s: %w", p.Slug, err)
			}
		}
		for _, i := range in.Integrations {
			if err := a.integration(ctx, i); err != nil {
				return fmt.Errorf("integration %s: %w", i.Slug, err)
			}
		}
		for _, w := range in.Workloads {
			if err := a.workload(ctx, w); err != nil {
				return fmt.Errorf("workload %s: %w", w.ClientID, err)
			}
		}
		done = a.done
		return nil
	})
	if err != nil {
		return nil, err
	}
	return done, nil
}

// lockConfiguration serializes with admissions and online changes.
func lockConfiguration(ctx context.Context, tx pgx.Tx, known int) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(aegis.configuration_key())`); err != nil {
		return err
	}
	if err := checkSchema(ctx, tx, known); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE aegis.tenants SET generation = generation + 1`)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("the installation has no tenant yet, run seed first")
	}
	return err
}

type applier struct {
	tx     pgx.Tx
	record func(model.Event) error
	done   []string

	identify func(issuer, subject string) string
}

func (a *applier) note(format string, args ...any) {
	a.done = append(a.done, fmt.Sprintf(format, args...))
}

func (a *applier) person(ctx context.Context, p PersonState) error {
	var id uuid.UUID
	var name, issuer, subject string
	var active bool
	err := a.tx.QueryRow(ctx, `SELECT id, display_name, status = 'active', coalesce(oidc_issuer, ''), coalesce(oidc_subject, '') FROM aegis.people WHERE slug = $1`, p.Slug).
		Scan(&id, &name, &active, &issuer, &subject)
	status := map[bool]string{true: "active", false: "disabled"}[p.Active]
	summary := func(fields map[string]any) map[string]any { fields["person_id"] = id.String(); return fields }
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		id = uuid.New()
		if _, err := a.tx.Exec(ctx, `INSERT INTO aegis.people (tenant_id, id, slug, display_name, status, oidc_issuer, oidc_subject)
			VALUES (aegis.current_tenant(), $1, $2, $3, $4, nullif($5, ''), nullif($6, ''))`, id, p.Slug, p.DisplayName, status, p.Issuer, p.Subject); err != nil {
			return err
		}
		a.note("added person %s", p.Slug)
		if err := a.record(model.Event{Kind: model.KindMembershipChanged, SafeSummary: summary(map[string]any{
			"change": "created", "status": status, "identity": a.identify(p.Issuer, p.Subject)})}); err != nil {
			return err
		}
	case err != nil:
		return err
	case name != p.DisplayName || active != p.Active || issuer != p.Issuer || subject != p.Subject:
		if _, err := a.tx.Exec(ctx, `UPDATE aegis.people SET display_name = $2, status = $3, oidc_issuer = nullif($4, ''), oidc_subject = nullif($5, '') WHERE id = $1`,
			id, p.DisplayName, status, p.Issuer, p.Subject); err != nil {
			return err
		}
		// An existing session must not survive a changed identity or status.
		if _, err := a.tx.Exec(ctx, `UPDATE aegis.sessions SET revoked_at = clock_timestamp() WHERE person_id = $1 AND revoked_at IS NULL`, id); err != nil {
			return err
		}
		a.note("changed person %s", p.Slug)
		var changes []string
		fields := map[string]any{"status": status}
		if name != p.DisplayName {
			changes = append(changes, "name")
		}
		if active != p.Active {
			changes = append(changes, "status")
		}
		if issuer != p.Issuer || subject != p.Subject {
			// Whoever signs in as this person is now someone else.
			changes = append(changes, "identity")
			fields["identity_before"], fields["identity"] = a.identify(issuer, subject), a.identify(p.Issuer, p.Subject)
		}
		fields["change"] = strings.Join(changes, ",")
		if err := a.record(model.Event{Kind: model.KindMembershipChanged, SafeSummary: summary(fields)}); err != nil {
			return err
		}
	}
	var current []string
	if err := a.tx.QueryRow(ctx, `SELECT array(SELECT role FROM aegis.memberships WHERE person_id = $1 AND status = 'active')`, id).Scan(&current); err != nil {
		return err
	}
	set := func(role, status string) error {
		if _, err := a.tx.Exec(ctx, `INSERT INTO aegis.memberships (tenant_id, person_id, role, status) VALUES (aegis.current_tenant(), $1, $2, $3)
			ON CONFLICT (tenant_id, person_id, role) DO UPDATE SET status = excluded.status, updated_at = clock_timestamp()`, id, role, status); err != nil {
			return err
		}
		a.note("%s role %s for %s", status, role, p.Slug)
		return a.record(model.Event{Kind: model.KindMembershipChanged, SafeSummary: summary(map[string]any{"role": role, "status": status})})
	}
	for _, role := range p.Roles {
		if !slices.Contains(current, role) {
			if err := set(role, "active"); err != nil {
				return err
			}
		}
	}
	for _, role := range current {
		if !slices.Contains(p.Roles, role) {
			if err := set(role, "revoked"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *applier) integration(ctx context.Context, i IntegrationState) error {
	var id uuid.UUID
	var revision int
	var now IntegrationState
	err := a.tx.QueryRow(ctx, `SELECT i.id, r.revision, i.slug, r.connector, r.target_ref, r.target_label, coalesce(r.read_credential, ''), coalesce(r.write_credential, ''), r.catalog_digest
		FROM aegis.integrations i JOIN aegis.integration_revisions r ON r.tenant_id = i.tenant_id AND r.integration_id = i.id AND r.revision = i.active_revision
		WHERE i.slug = $1`, i.Slug).
		Scan(&id, &revision, &now.Slug, &now.Connector, &now.TargetRef, &now.TargetLabel, &now.ReadCredential, &now.WriteCredential, &now.CatalogDigest)
	fresh := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !fresh {
		return err
	}
	if !fresh && i.NoTools {
		// Without tools the digest says nothing. A release that calculates another
		// one must not write a revision for it.
		now.NoTools, i.CatalogDigest = true, now.CatalogDigest
	}
	if !fresh && now == i {
		return nil
	}
	if fresh {
		id = uuid.New()
		if _, err := a.tx.Exec(ctx, `INSERT INTO aegis.integrations (tenant_id, id, slug, active_revision) VALUES (aegis.current_tenant(), $1, $2, 1)`, id, i.Slug); err != nil {
			return err
		}
	}
	revision++
	if _, err := a.tx.Exec(ctx, `INSERT INTO aegis.integration_revisions (tenant_id, integration_id, revision, connector, target_ref, target_label, read_credential, write_credential, catalog_digest)
		VALUES (aegis.current_tenant(), $1, $2, $3, $4, $5, nullif($6, ''), nullif($7, ''), $8)`,
		id, revision, i.Connector, i.TargetRef, i.TargetLabel, i.ReadCredential, i.WriteCredential, i.CatalogDigest); err != nil {
		return err
	}
	if _, err := a.tx.Exec(ctx, `UPDATE aegis.integrations SET active_revision = $2 WHERE id = $1`, id, revision); err != nil {
		return err
	}
	a.note("integration %s is now revision %d", i.Slug, revision)
	return a.record(model.Event{Kind: model.KindIntegrationChanged, IntegrationID: &id, IntegrationRevision: &revision,
		SafeSummary: map[string]any{"connector": i.Connector, "target_ref": i.TargetRef, "read_credential": i.ReadCredential, "write_credential": i.WriteCredential}})
}

func (a *applier) workload(ctx context.Context, w WorkloadState) error {
	var agent uuid.UUID
	err := a.tx.QueryRow(ctx, `SELECT id FROM aegis.agents WHERE slug = $1`, w.Agent).Scan(&agent)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("agent %s does not exist", w.Agent)
	}
	if err != nil {
		return err
	}
	status := map[bool]string{true: "active", false: "revoked"}[w.Active]
	var id, current uuid.UUID
	var now string
	err = a.tx.QueryRow(ctx, `SELECT id, agent_id, status FROM aegis.workload_bindings WHERE issuer = $1 AND client_id = $2`, w.Issuer, w.ClientID).Scan(&id, &current, &now)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		id = uuid.New()
		// There is nothing to revoke yet, so the clock leeway must not refuse the
		// first token.
		_, err = a.tx.Exec(ctx, `INSERT INTO aegis.workload_bindings (tenant_id, id, issuer, client_id, agent_id, status, not_before)
			VALUES (aegis.current_tenant(), $1, $2, $3, $4, $5, date_trunc('second', clock_timestamp()) - interval '5 seconds')`,
			id, w.Issuer, w.ClientID, agent, status)
	case err != nil:
	case current == agent && now == status:
		return nil
	default:
		// Tokens from before the change must not act as another agent.
		_, err = a.tx.Exec(ctx, `UPDATE aegis.workload_bindings SET agent_id = $2, status = $3, not_before = greatest(not_before, clock_timestamp()) WHERE id = $1`, id, agent, status)
	}
	if err != nil {
		return err
	}
	a.note("client %s is %s for agent %s", w.ClientID, status, w.Agent)
	return a.record(model.Event{Kind: model.KindWorkloadBound, AgentID: &agent, SafeSummary: map[string]any{"binding_id": id.String(), "client_id": w.ClientID, "status": status}})
}

// Revisions is what the check and the comparison of a stored policy revision
// need. It holds the slugs of all agents and integrations.
type Revisions struct {
	Stored, Active       model.PolicyRevision
	Agents, Integrations map[uuid.UUID]string
	rules                int
}

// Same reports whether the active policy already has the stored content. The
// digest alone does not tell, because the content of a row can be damaged.
func (r Revisions) Same() bool {
	return r.Stored.Digest == r.Active.Digest && bytes.Equal(r.Stored.Content, r.Active.Content)
}

// Revisions reads a stored revision and the active one. It takes no lock, so a
// comparison of the two holds up nothing.
func (s OwnerStore) Revisions(ctx context.Context, revision int) (out Revisions, err error) {
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		out, err = revisions(ctx, tx, revision)
		return err
	})
	if errors.Is(err, ports.ErrCommitUncertain) {
		// Nothing was written, so nothing is in doubt.
		err = ports.ErrUnavailable
	}
	return out, err
}

func revisions(ctx context.Context, tx pgx.Tx, revision int) (out Revisions, err error) {
	read := func(revision int) (p model.PolicyRevision, rules int, err error) {
		var content string
		err = tx.QueryRow(ctx, `SELECT revision, digest, content, rule_count FROM aegis.policies WHERE revision = $1`, revision).Scan(&p.Revision, &p.Digest, &content, &rules)
		if errors.Is(err, pgx.ErrNoRows) {
			err = fmt.Errorf("policy revision %s does not exist", model.RevisionLabel(revision))
		}
		p.Content = []byte(content)
		return p, rules, err
	}
	var active int
	if err := tx.QueryRow(ctx, `SELECT active_policy_revision FROM aegis.tenants`).Scan(&active); err != nil {
		return out, err
	}
	if out.Active, _, err = read(active); err != nil {
		return out, err
	}
	if out.Stored, out.rules, err = read(revision); err != nil {
		return out, err
	}
	if out.Agents, err = slugs(ctx, tx, `SELECT id, slug FROM aegis.agents`); err != nil {
		return out, err
	}
	out.Integrations, err = slugs(ctx, tx, `SELECT id, slug FROM aegis.integrations`)
	return out, err
}

// Republication publishes a stored policy revision again.
type Republication struct {
	Revision int
	// Replaces is the revision that must be active. Another one may have become
	// active since the operator looked at the difference.
	Replaces int
	// Publisher is the slug of the operator who answers for the policy. That
	// person cannot vote on its reviews.
	Publisher string
}

// ErrUnchanged means that the active policy already has the content that was to
// be published. Nothing was recorded.
var ErrUnchanged = errors.New("the active policy has the same content")

// NotActiveError means that another revision is active than the one to replace.
type NotActiveError struct{ Active, Expected int }

func (e *NotActiveError) Error() string {
	return fmt.Sprintf("%s is active and not %s, so nothing was changed", model.RevisionLabel(e.Active), model.RevisionLabel(e.Expected))
}

// Republish copies a stored revision to a new one and makes it active. It returns
// the active revision, also with ErrUnchanged. The caller has checked the stored
// document. It cannot change, and no agent or integration is ever deleted.
func (s OwnerStore) Republish(ctx context.Context, in Republication, record Append) (now int, err error) {
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockConfiguration(ctx, tx, s.known); err != nil {
			return err
		}
		found, err := revisions(ctx, tx, in.Revision)
		if err != nil {
			return err
		}
		now = found.Active.Revision
		if found.Same() {
			return ErrUnchanged
		}
		if now != in.Replaces {
			return &NotActiveError{Active: now, Expected: in.Replaces}
		}
		var publisher uuid.UUID
		err = tx.QueryRow(ctx, `SELECT p.id FROM aegis.people p JOIN aegis.memberships m ON m.tenant_id = p.tenant_id AND m.person_id = p.id
			WHERE p.slug = $1 AND p.status = 'active' AND m.role = 'operator' AND m.status = 'active'`, in.Publisher).Scan(&publisher)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("person %s is not an active operator", in.Publisher)
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO aegis.policies (tenant_id, revision, policy_id, schema, content, digest, rule_count, publisher_id)
			SELECT tenant_id, $2, policy_id, schema, content, digest, rule_count, $3 FROM aegis.policies WHERE revision = $1 RETURNING revision`,
			in.Revision, now+1, publisher).Scan(&now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT aegis.activate_policy($1)`, now); err != nil {
			return err
		}
		return record(ctx, ledger{tx}, model.Event{ActorType: model.ActorOffline, Kind: model.KindPolicyPublished, PolicyRevision: &now, PolicyDigest: &found.Stored.Digest,
			SafeSummary: map[string]any{"rule_count": found.rules, "copy_of_revision": in.Revision, "publisher_id": publisher.String()}})
	})
	return now, err
}

func slugs(ctx context.Context, tx pgx.Tx, sql string) (map[uuid.UUID]string, error) {
	rows, err := tx.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]string{}
	var id uuid.UUID
	var slug string
	_, err = pgx.ForEachRow(rows, []any{&id, &slug}, func() error { out[id] = slug; return nil })
	return out, err
}

// Unfreeze reopens dispatch if the newest report confirmed the ledger after
// the freeze and including the event of it. A restored report can carry a later
// time, but it cannot name an event that did not exist.
func (s OwnerStore) Unfreeze(ctx context.Context, record Append) error {
	return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockConfiguration(ctx, tx, s.known); err != nil {
			return err
		}
		var frozen, confirmed bool
		var seq int64
		err := tx.QueryRow(ctx, `SELECT t.frozen_at IS NOT NULL, coalesce(n.status = 'verified' AND n.reported_at > t.frozen_at
				AND n.seq >= (SELECT coalesce(max(seq), 0) FROM aegis.events WHERE kind = 'dispatch.frozen'), false), coalesce(n.seq, 0)
			FROM aegis.tenants t LEFT JOIN LATERAL (SELECT status, reported_at, seq FROM aegis.checkpoints ORDER BY reported_at DESC LIMIT 1) n ON true`).
			Scan(&frozen, &confirmed, &seq)
		switch {
		case err != nil:
			return err
		case !frozen:
			return errors.New("dispatch is not frozen")
		case !confirmed:
			return errors.New("the verifier has not confirmed the ledger since the freeze")
		}
		if _, err := tx.Exec(ctx, `UPDATE aegis.tenants SET frozen_at = NULL, frozen_reason = NULL`); err != nil {
			return err
		}
		return record(ctx, ledger{tx}, model.Event{ActorType: model.ActorOffline, Kind: model.KindDispatchUnfrozen, SafeSummary: map[string]any{"confirmed_seq": fmt.Sprint(seq)}})
	})
}
