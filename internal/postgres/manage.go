package postgres

import (
	"context"
	"errors"
	"strconv"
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
	return s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, &sessionTx{ledger{tx}, s.known}) })
}

type sessionTx struct {
	ledger
	known int
}

func (t *sessionTx) LockConfig(ctx context.Context) (model.Config, error) {
	return lockConfigShared(ctx, t, t.known)
}

func (t *sessionTx) Person(ctx context.Context, id uuid.UUID) (ports.Person, error) {
	return t.person(ctx, `p.id = $1`, id)
}

func (t *sessionTx) PersonBySubject(ctx context.Context, issuer, subject string) (ports.Person, error) {
	return t.person(ctx, `p.oidc_issuer = $1 AND p.oidc_subject = $2`, issuer, subject)
}

func (t *sessionTx) person(ctx context.Context, where string, args ...any) (ports.Person, error) {
	var p ports.Person
	err := t.QueryRow(ctx, `SELECT `+personColumns+` FROM aegis.people p WHERE `+where, args...).Scan(personFields(&p)...)
	return p, classify(err)
}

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

const callOverdue = `coalesce(c.state IN ('pending', 'approved') AND ap.expires_at <= clock_timestamp(), false)`

const recordSelect = `SELECT c.id, c.request_id, coalesce(c.credential_id, c.workload_id), c.agent_id, a.owner_id, a.slug, p.display_name, c.tool, c.effect, c.resource,
		i.slug, c.integration_id, c.integration_revision, c.policy_revision, c.state, c.decision, c.reason, c.matched_rules,
		c.safe_summary, c.created_at, c.completed_at, c.dispatched_at, c.receipt_ref, ap.id, ` + callOverdue + `, c.workload_id IS NOT NULL
	FROM aegis.calls c
	LEFT JOIN aegis.approvals ap ON ap.tenant_id = c.tenant_id AND ap.call_id = c.id
	JOIN aegis.agents a ON a.tenant_id = c.tenant_id AND a.id = c.agent_id
	JOIN aegis.people p ON p.tenant_id = a.tenant_id AND p.id = a.owner_id
	JOIN aegis.integrations i ON i.tenant_id = c.tenant_id AND i.id = c.integration_id `

func callRecordFields(c *ports.CallRecord) []any {
	return []any{&c.ID, &c.RequestID, &c.CredentialID, &c.AgentID, &c.OwnerID, &c.Agent, &c.Owner, &c.Tool, &c.Effect,
		&c.Resource, &c.Integration, &c.IntegrationID, &c.IntegrationRevision, &c.PolicyRevision, &c.State, &c.Decision,
		&c.Reason, &c.MatchedRules, &c.SafeSummary, &c.CreatedAt, &c.CompletedAt, &c.DispatchedAt, &c.ReceiptRef, &c.ApprovalID, &c.Overdue, &c.Workload}
}

// Call returns the management view of one call.
func (s ManageStore) Call(ctx context.Context, id uuid.UUID) (ports.CallRecord, error) {
	var c ports.CallRecord
	err := s.query(ctx, one(callRecordFields(&c)...), recordSelect+`WHERE c.id = $1`, id)
	return c, err
}

// RecentCalls returns the newest calls of each kind of access, and for each one
// how many calls a limit counted before it. All reads see the same moment, and
// each one passes once over the calls of an agent.
func (s ManageStore) RecentCalls(ctx context.Context, of []ports.Access, counted map[ports.Access]bool, each, within int) (calls []ports.RecentCall, older []bool, err error) {
	err = s.snapshot(ctx, func(ctx context.Context, tx pgx.Tx) error {
		calls, older, err = recentCalls{tx, counted, each, within}.read(ctx, of)
		return err
	})
	return calls, older, err
}

type recentCalls struct {
	tx           pgx.Tx
	counted      map[ports.Access]bool
	each, within int
}

func (q recentCalls) read(ctx context.Context, of []ports.Access) (calls []ports.RecentCall, older []bool, err error) {
	asked := map[ports.Access]int{}
	oldest, limited := map[uuid.UUID]*time.Time{}, map[uuid.UUID]bool{}
	var agents []string
	for i, a := range of {
		asked[a] = i
		limited[a.Agent] = limited[a.Agent] || q.counted[a]
		if _, known := oldest[a.Agent]; !known {
			oldest[a.Agent] = nil
			agents = append(agents, a.Agent.String())
		}
	}

	// The newest calls of each agent, in groups.
	type group struct {
		ports.Access
		matched int
		since   *time.Time
		beyond  bool
	}
	groups, err := listIn(ctx, q.tx, func(v *group) []any {
		return []any{&v.Agent, &v.Integration, &v.Tool, &v.matched, &v.since, &v.beyond}
	}, `SELECT g.agent_id, m.integration_id, m.tool, m.matched, m.since, m.beyond
		FROM unnest($1::text[]::uuid[]) AS g(agent_id) CROSS JOIN LATERAL (
			SELECT integration_id, tool, count(*) FILTER (WHERE nth <= $3) AS matched,
				min(created_at) FILTER (WHERE nth <= $3 AND place <= $2) AS since, max(nth) > $3 AS beyond FROM (
				SELECT integration_id, tool, created_at, nth, row_number() OVER (PARTITION BY integration_id, tool ORDER BY nth) AS place FROM (
					SELECT integration_id, tool, created_at, row_number() OVER (ORDER BY created_at DESC) AS nth
					FROM aegis.calls WHERE agent_id = g.agent_id ORDER BY created_at DESC LIMIT $3 + 1) newest) placed
			GROUP BY integration_id, tool) m`, agents, q.each, q.within)
	if err != nil {
		return nil, nil, err
	}
	since, beyond := make([]*time.Time, len(of)), map[uuid.UUID]bool{}
	older = make([]bool, len(of))
	for _, v := range groups {
		beyond[v.Agent] = beyond[v.Agent] || v.beyond
		i, wanted := asked[v.Access]
		if !wanted || v.since == nil {
			continue
		}
		since[i], older[i] = v.since, v.matched > q.each
		if first := oldest[v.Agent]; first == nil || v.since.Before(*first) {
			oldest[v.Agent] = v.since
		}
	}
	for i, a := range of {
		older[i] = older[i] || beyond[a.Agent]
	}

	// from is where the first window begins. Without a limit nobody asks for the
	// hour before the first call. Row security keeps a condition out of the index
	// if it computes the time from another column.
	agents = nil
	var first, from []time.Time
	for id, t := range oldest {
		if t != nil {
			begin := *t
			if limited[id] {
				begin = begin.Add(-model.WindowHour.Length())
			}
			agents, first, from = append(agents, id.String()), append(first, *t), append(from, begin)
		}
	}
	const started = `unnest($1::text[]::uuid[], $2::timestamptz[]) AS g(agent_id, started)`
	// A limit counts what is younger than its window and older than the call. The
	// database keeps microseconds, so one of them stands for "more than".
	before := func(window string) string {
		return `count(*) FILTER (WHERE ` + taken + `) OVER (made RANGE BETWEEN ` + window + `::interval PRECEDING AND interval '1 microsecond' PRECEDING)`
	}
	type count struct {
		ports.Access
		id           uuid.UUID
		at           time.Time
		minute, hour int
	}
	counts, err := listIn(ctx, q.tx, func(v *count) []any {
		return []any{&v.Agent, &v.Integration, &v.Tool, &v.id, &v.at, &v.minute, &v.hour}
	}, `SELECT g.agent_id, m.integration_id, m.tool, m.id, m.created_at, m.minute, m.hour
		FROM unnest($1::text[]::uuid[], $2::timestamptz[], $3::timestamptz[]) AS g(agent_id, started, first) CROSS JOIN LATERAL (
			SELECT id, integration_id, tool, created_at, `+before("$4")+` AS minute, `+before("$5")+` AS hour,
				row_number() OVER (PARTITION BY integration_id, tool ORDER BY created_at DESC) AS place
			FROM aegis.calls WHERE agent_id = g.agent_id AND created_at >= g.started AND (created_at >= g.first OR `+taken+`)
			WINDOW made AS (PARTITION BY integration_id, tool ORDER BY created_at)) m
		WHERE m.place <= $6 AND m.created_at >= g.first`,
		agents, from, first, model.WindowMinute.Length()-time.Microsecond, model.WindowHour.Length()-time.Microsecond, q.each)
	if err != nil {
		return nil, nil, err
	}

	// A review that the configuration ended gave its place back, but not to the
	// calls before that. The end of a review follows the change by some seconds,
	// so a count close to it can differ by that review.
	type place struct {
		ports.Access
		taken, freed time.Time
	}
	places, err := listIn(ctx, q.tx, func(v *place) []any { return []any{&v.Agent, &v.Integration, &v.Tool, &v.taken, &v.freed} },
		`SELECT g.agent_id, i.integration_id, i.tool, i.created_at, i.closed_at FROM `+started+` CROSS JOIN LATERAL (
			SELECT c.integration_id, c.tool, c.created_at, (SELECT closed_at FROM aegis.approvals WHERE call_id = c.id) FROM aegis.calls c
			WHERE agent_id = g.agent_id AND created_at >= g.started AND state = 'invalidated') i
		WHERE i.closed_at IS NOT NULL`, agents, from)
	if err != nil {
		return nil, nil, err
	}
	held := map[ports.Access][]place{}
	for _, v := range places {
		held[v.Access] = append(held[v.Access], v)
	}
	var ids []string
	used := map[uuid.UUID]map[model.Window]int{}
	for _, v := range counts {
		if i, wanted := asked[v.Access]; wanted && since[i] != nil && !v.at.Before(*since[i]) {
			ids = append(ids, v.id.String())
			if q.counted[v.Access] {
				used[v.id] = map[model.Window]int{model.WindowMinute: v.minute, model.WindowHour: v.hour}
			}
		}
	}
	records, err := listIn(ctx, q.tx, callRecordFields, recordSelect+`WHERE c.id = ANY($1::text[]::uuid[]) ORDER BY c.created_at DESC, c.id DESC`, ids)
	if err != nil {
		return nil, nil, err
	}
	calls = make([]ports.RecentCall, len(records))
	for i, c := range records {
		c.SafeSummary = wholeNumbers(c.SafeSummary)
		for _, v := range held[ports.Access{Agent: c.AgentID, Integration: c.IntegrationID, Tool: c.Tool}] {
			for w := range used[c.ID] {
				if v.taken.Before(c.CreatedAt) && v.freed.After(c.CreatedAt) && c.CreatedAt.Sub(v.taken) < w.Length() {
					used[c.ID][w]++
				}
			}
		}
		calls[i] = ports.RecentCall{CallRecord: c, Used: used[c.ID]}
	}
	return calls, older, nil
}

// callWindow bounds how many calls of one state a page examines for an owner.
// Someone whose agents have few of them would otherwise read the whole history
// and hold a connection that votes and revocations need.
const callWindow = 50_000

// Calls lists the calls that are in one state now. A call whose review has run
// out is expired and no longer open, even before the sweep has stored it.
func (s ManageStore) Calls(ctx context.Context, f ports.CallFilter) (ports.CallPage, error) {
	var out ports.CallPage
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		out = ports.CallPage{}
		return callList{tx, f}.read(ctx, &out)
	})
	return out, err
}

type callList struct {
	tx pgx.Tx
	f  ports.CallFilter
}

func (q callList) read(ctx context.Context, out *ports.CallPage) error {
	order, beyond, within := "DESC", "<", ">="
	if q.f.Oldest {
		order, beyond, within = "ASC", ">", "<="
	}
	args := []any{q.f.State}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	place := func(compare string, c *ports.CallCursor) string {
		return ` AND (c.created_at, c.id) ` + compare + ` (` + arg(c.CreatedAt) + `, ` + arg(c.ID) + `)`
	}
	where, sorted := "", ` ORDER BY c.created_at `+order+`, c.id `+order+` LIMIT `
	if q.f.After != nil {
		where = place(beyond, q.f.After)
	}
	if q.f.OwnedBy != nil {
		var last ports.CallCursor
		// The number is part of the text. As a parameter it is unknown to a plan
		// that is kept, and in a long history some pages took ten times as long.
		err := q.tx.QueryRow(ctx, `SELECT c.created_at, c.id FROM aegis.calls c WHERE c.state = $1`+where+sorted+`1 OFFSET `+strconv.Itoa(callWindow-1), args...).Scan(&last.CreatedAt, &last.ID)
		switch {
		case err == nil:
			out.End = &last
			where += place(within, &last)
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		where += ` AND c.agent_id IN (SELECT id FROM aegis.agents WHERE owner_id = ` + arg(*q.f.OwnedBy) + `)`
	}
	sorted += arg(q.f.Limit)
	// Without an owner every part stops after one page of an index. For an owner
	// it stops at the end of the window.
	pick := func(state, overdue string) string {
		return `(SELECT c.id FROM aegis.calls c LEFT JOIN aegis.approvals ap ON ap.tenant_id = c.tenant_id AND ap.call_id = c.id
			WHERE ` + state + ` AND ` + overdue + callOverdue + where + sorted + `)`
	}
	found := pick(`c.state = $1`, `NOT `)
	if q.f.State == model.StateExpired {
		found += ` UNION ALL ` + pick(`c.state IN ('pending', 'approved')`, ``)
	}
	rows, err := q.tx.Query(ctx, recordSelect+`WHERE c.id IN (`+found+`)`+sorted, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c ports.CallRecord
		if err := rows.Scan(callRecordFields(&c)...); err != nil {
			return err
		}
		out.Items = append(out.Items, c)
	}
	return rows.Err()
}
