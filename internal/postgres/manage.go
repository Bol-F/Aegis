package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// ManageStore uses the aegis_manage role.
type ManageStore struct{ *DB }

var (
	_ ports.SessionStore  = ManageStore{}
	_ ports.Investigation = ManageStore{}
)

// ReaderCredential finds a demo sign-in token by its public key ID.
func (s ManageStore) ReaderCredential(ctx context.Context, keyID string) (ports.ReaderCredential, error) {
	var c ports.ReaderCredential
	err := s.query(ctx, one(&c.ID, &c.PersonID, &c.Digest, &c.Usable), `
		SELECT id, person_id, digest, revoked_at IS NULL AND (expires_at IS NULL OR expires_at > clock_timestamp())
		FROM aegis.credentials WHERE key_id = $1`, keyID)
	return c, err
}

// LiveSession finds a usable session and refreshes its idle timer if a person
// was active.
func (s ManageStore) LiveSession(ctx context.Context, digest []byte, idle time.Duration, active bool) (ports.Session, error) {
	var out ports.Session
	var stale bool
	err := s.query(ctx, one(&out.ID, &out.PersonID, &out.ExpiresAt, &out.MFA, &stale), `
		SELECT id, person_id, expires_at, mfa, last_seen_at < clock_timestamp() - interval '30 seconds'
		FROM aegis.sessions
		WHERE digest = $1 AND revoked_at IS NULL AND expires_at > clock_timestamp() AND last_seen_at > clock_timestamp() - $2::interval`,
		digest, idle)
	if err != nil || !stale || !active {
		return out, err
	}
	// Write at most twice a minute per session.
	return out, s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE aegis.sessions SET last_seen_at = clock_timestamp() WHERE id = $1 AND revoked_at IS NULL`, out.ID)
		return err
	})
}

const personColumns = `p.id, p.slug, p.display_name, p.status = 'active',
	array(SELECT m.role FROM aegis.memberships m WHERE m.tenant_id = p.tenant_id AND m.person_id = p.id AND m.status = 'active' ORDER BY m.role)`

func personFields(p *ports.Person) []any {
	return []any{&p.ID, &p.Slug, &p.DisplayName, &p.Active, &p.Roles}
}

// Person returns a person with the currently active roles.
func (s ManageStore) Person(ctx context.Context, id uuid.UUID) (ports.Person, error) {
	var p ports.Person
	err := s.query(ctx, one(personFields(&p)...), `SELECT `+personColumns+` FROM aegis.people p WHERE p.id = $1`, id)
	return p, err
}

// PersonBySubject resolves a provider identity to a provisioned person.
func (s ManageStore) PersonBySubject(ctx context.Context, issuer, subject string) (ports.Person, error) {
	var p ports.Person
	err := s.query(ctx, one(personFields(&p)...), `SELECT `+personColumns+` FROM aegis.people p WHERE p.oidc_issuer = $1 AND p.oidc_subject = $2`, issuer, subject)
	return p, err
}

// InSessionTx runs a session change with its evidence.
func (s ManageStore) InSessionTx(ctx context.Context, fn func(context.Context, ports.SessionTx) error) error {
	return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, &sessionTx{ledger{tx}}) })
}

type sessionTx struct{ ledger }

func (t *sessionTx) InsertSession(ctx context.Context, id, person uuid.UUID, credential *uuid.UUID, mfa bool, digest []byte, lifetime time.Duration) (time.Time, error) {
	var expires time.Time
	err := t.QueryRow(ctx, `
		INSERT INTO aegis.sessions (tenant_id, id, digest, person_id, credential_id, mfa, expires_at)
		VALUES (aegis.current_tenant(), $1, $2, $3, $4, $5, clock_timestamp() + $6::interval) RETURNING expires_at`,
		id, digest, person, credential, mfa, lifetime).Scan(&expires)
	return expires, classify(err)
}

func (t *sessionTx) RevokeSession(ctx context.Context, id uuid.UUID) (bool, error) {
	tag, err := t.Exec(ctx, `UPDATE aegis.sessions SET revoked_at = clock_timestamp() WHERE id = $1 AND revoked_at IS NULL`, id)
	return tag.RowsAffected() == 1, classify(err)
}

// TenantLabel returns the tenant's display slug.
func (s ManageStore) TenantLabel(ctx context.Context) (string, error) {
	var slug string
	err := s.query(ctx, one(&slug), `SELECT slug FROM aegis.tenants`)
	return slug, err
}

// Events returns one page of the ledger.
func (s ManageStore) Events(ctx context.Context, f ports.EventFilter) (ports.EventPage, error) {
	var where []string
	var args []any
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	add := func(format string, v any) { where = append(where, fmt.Sprintf(format, arg(v))) }
	// Read the ledger end and the page from one snapshot, so that Examined
	// never skips a row that a concurrent append makes visible in between.
	end := `(SELECT coalesce(max(seq), 0) FROM aegis.events)`
	if f.After != nil {
		add("e.seq > %s", *f.After)
	}
	if f.Before != nil {
		add("e.seq < %s", *f.Before)
	}
	if f.From != nil {
		add("e.at >= %s", f.From.UTC().Format(model.TimeFormat))
	}
	if f.To != nil {
		add("e.at < %s", f.To.UTC().Format(model.TimeFormat))
	}
	if f.Agent != "" {
		add("a.slug = %s", f.Agent)
	}
	if f.Tool != "" {
		add("e.tool = %s", f.Tool)
	}
	if f.CallID != nil {
		add("e.call_id = %s", *f.CallID)
	}
	if f.Decision != "" {
		add("e.decision = %s", f.Decision)
	}
	if f.OwnedBy != nil {
		add("a.owner_id = %s", *f.OwnedBy)
	}
	condition := "true"
	if len(where) > 0 {
		condition = strings.Join(where, " AND ")
	}
	order := "DESC"
	if f.After != nil {
		order = "ASC"
	}
	sql := `WITH page AS (
			SELECT e.seq, e.payload::text AS payload,
				coalesce(p.display_name, actor_agent.slug) AS actor, a.slug AS agent
			FROM aegis.events e
			LEFT JOIN aegis.agents a ON a.tenant_id = e.tenant_id AND a.id = e.agent_id
			LEFT JOIN aegis.people p ON p.tenant_id = e.tenant_id AND e.payload ->> 'actor_type' = 'person' AND p.id::text = e.payload ->> 'actor_id'
			LEFT JOIN aegis.agents actor_agent ON actor_agent.tenant_id = e.tenant_id AND e.payload ->> 'actor_type' = 'agent' AND actor_agent.id::text = e.payload ->> 'actor_id'
			WHERE ` + condition + ` ORDER BY e.seq ` + order + ` LIMIT ` + arg(f.Limit+1) + `)
		SELECT ` + end + `, page.seq, page.payload, page.actor, page.agent
		FROM (SELECT 1) one_row LEFT JOIN page ON true ORDER BY page.seq ` + order
	var out ports.EventPage
	err := s.query(ctx, func(rows pgx.Rows) error {
		for rows.Next() {
			var seq *int64
			var payload *string
			var e ports.StoredEvent
			if err := rows.Scan(&out.Examined, &seq, &payload, &e.ActorLabel, &e.AgentLabel); err != nil {
				return err
			}
			if seq == nil {
				continue
			}
			e.Seq, e.Payload = *seq, []byte(*payload)
			out.Items = append(out.Items, e)
		}
		return nil
	}, sql, args...)
	if err != nil {
		return ports.EventPage{}, err
	}
	if len(out.Items) > f.Limit {
		out.HasMore = true
		out.Items = out.Items[:f.Limit]
		if f.After != nil {
			out.Examined = out.Items[f.Limit-1].Seq
		}
	}
	return out, nil
}

// Call returns the management view of one call.
func (s ManageStore) Call(ctx context.Context, id uuid.UUID) (ports.CallRecord, error) {
	c := ports.CallRecord{ID: id}
	err := s.query(ctx, one(&c.RequestID, &c.CredentialID, &c.AgentID, &c.OwnerID, &c.Agent, &c.Owner, &c.Tool, &c.Effect,
		&c.Resource, &c.Integration, &c.IntegrationID, &c.IntegrationRevision, &c.PolicyRevision, &c.State, &c.Decision,
		&c.Reason, &c.MatchedRules, &c.SafeSummary, &c.CreatedAt, &c.CompletedAt, &c.DispatchedAt, &c.ReceiptRef, &c.ApprovalID, &c.Overdue), `
		SELECT c.request_id, c.credential_id, c.agent_id, a.owner_id, a.slug, p.display_name, c.tool, c.effect, c.resource,
			i.slug, c.integration_id, c.integration_revision, c.policy_revision, c.state, c.decision, c.reason, c.matched_rules,
			c.safe_summary, c.created_at, c.completed_at, c.dispatched_at, c.receipt_ref, ap.id,
			coalesce(c.state IN ('pending', 'approved') AND ap.expires_at <= clock_timestamp(), false)
		FROM aegis.calls c
		LEFT JOIN aegis.approvals ap ON ap.tenant_id = c.tenant_id AND ap.call_id = c.id
		JOIN aegis.agents a ON a.tenant_id = c.tenant_id AND a.id = c.agent_id
		JOIN aegis.people p ON p.tenant_id = a.tenant_id AND p.id = a.owner_id
		JOIN aegis.integrations i ON i.tenant_id = c.tenant_id AND i.id = c.integration_id
		WHERE c.id = $1`, id)
	return c, err
}
