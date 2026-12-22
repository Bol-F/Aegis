package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// feedWindow bounds how many events one page examines. A filter that matches
// little would otherwise read the whole ledger and hold a connection that
// votes and revocations need. The caller continues from the returned cursor.
const feedWindow = 50_000

// Events returns one page of the ledger.
func (s ManageStore) Events(ctx context.Context, f ports.EventFilter) (ports.EventPage, error) {
	var out ports.EventPage
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		out = ports.EventPage{}
		return feed{tx, f}.read(ctx, &out)
	})
	return out, err
}

type feed struct {
	pgx.Tx
	f ports.EventFilter
}

// find returns one sequence, or false if no event matches.
func (q feed) find(ctx context.Context, sql string, args ...any) (int64, bool, error) {
	var seq int64
	err := q.QueryRow(ctx, sql, args...).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return seq, err == nil, classify(err)
}

func (q feed) read(ctx context.Context, out *ports.EventPage) error {
	f, forward := q.f, q.f.After != nil
	// Read the end first. Later appends then belong to the next poll.
	head, _, err := q.find(ctx, `SELECT seq FROM aegis.events ORDER BY seq DESC LIMIT 1`)
	if err != nil {
		return err
	}
	low, high := int64(1), head
	if forward {
		low = *f.After + 1
	}
	if f.Before != nil {
		high = min(high, *f.Before-1)
	}
	// Nothing above this was examined, so a poll must not skip it.
	out.Examined = high

	// Times rise with the sequence, so a time range is a sequence range.
	if f.From != nil {
		seq, ok, err := q.find(ctx, `SELECT seq FROM aegis.events WHERE at >= $1 ORDER BY at, seq LIMIT 1`, f.From.UTC().Format(model.TimeFormat))
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		low = max(low, seq)
	}
	if f.To != nil {
		seq, ok, err := q.find(ctx, `SELECT seq FROM aegis.events WHERE at < $1 ORDER BY at DESC, seq DESC LIMIT 1`, f.To.UTC().Format(model.TimeFormat))
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		high = min(high, seq)
	}
	var agents []uuid.UUID
	if f.Agent != "" || f.OwnedBy != nil {
		if err := q.QueryRow(ctx, `SELECT array(SELECT id FROM aegis.agents WHERE ($1 = '' OR slug = $1) AND ($2::uuid IS NULL OR owner_id = $2))`, f.Agent, f.OwnedBy).Scan(&agents); err != nil {
			return classify(err)
		}
		// Go straight to the first event of these agents.
		order, pick := "DESC", "max"
		if forward {
			order, pick = "ASC", "min"
		}
		var next *int64
		if err := q.QueryRow(ctx, `SELECT `+pick+`(n.seq) FROM unnest($1::uuid[]) a (id) CROSS JOIN LATERAL
			(SELECT e.seq FROM aegis.events e WHERE e.agent_id = a.id AND e.seq BETWEEN $2 AND $3 ORDER BY e.seq `+order+` LIMIT 1) n`, agents, low, high).Scan(&next); err != nil {
			return classify(err)
		}
		if next == nil {
			return nil
		}
		if forward {
			low = *next
		} else {
			high = *next
		}
	}
	first, last := low, high
	switch {
	case f.CallID != nil: // One call has few events and an index.
	case forward:
		last = min(high, low+feedWindow-1)
	default:
		first = max(low, high-feedWindow+1)
	}
	if out.Items, err = q.page(ctx, agents, first, last); err != nil {
		return err
	}
	switch {
	case len(out.Items) > f.Limit:
		out.HasMore, out.Items = true, out.Items[:f.Limit]
		end := out.Items[f.Limit-1].Seq
		if forward {
			out.Examined = end
		} else {
			out.NextBefore = &end
		}
	case forward && last < high:
		out.HasMore, out.Examined = true, last
	case !forward && first > low:
		out.HasMore, out.NextBefore = true, &first
	}
	return nil
}

// page returns one event more than the limit if there is one.
func (q feed) page(ctx context.Context, agents []uuid.UUID, first, last int64) ([]ports.StoredEvent, error) {
	args := []any{first, last}
	where := []string{"e.seq BETWEEN $1 AND $2"}
	add := func(format string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(format, len(args)))
	}
	if agents != nil {
		add("e.agent_id = ANY($%d::uuid[])", agents)
	}
	if q.f.Tool != "" {
		add("e.tool = $%d", q.f.Tool)
	}
	if q.f.Decision != "" {
		add("e.decision = $%d", q.f.Decision)
	}
	if q.f.CallID != nil {
		add("e.call_id = $%d", *q.f.CallID)
	}
	order := "DESC"
	if q.f.After != nil {
		order = "ASC"
	}
	args = append(args, q.f.Limit+1)
	rows, err := q.Query(ctx, `SELECT e.seq, e.payload::text, e.tag, coalesce(p.display_name, w.slug), a.slug
		FROM (SELECT e.* FROM aegis.events e WHERE `+strings.Join(where, " AND ")+` ORDER BY e.seq `+order+fmt.Sprintf(` LIMIT $%d`, len(args))+`) e
		LEFT JOIN aegis.agents a ON a.tenant_id = e.tenant_id AND a.id = e.agent_id
		LEFT JOIN aegis.people p ON p.tenant_id = e.tenant_id AND e.payload ->> 'actor_type' = 'person' AND p.id::text = e.payload ->> 'actor_id'
		LEFT JOIN aegis.agents w ON w.tenant_id = e.tenant_id AND e.payload ->> 'actor_type' = 'agent' AND w.id::text = e.payload ->> 'actor_id'
		ORDER BY e.seq `+order, args...)
	if err != nil {
		return nil, classify(err)
	}
	defer rows.Close()
	var out []ports.StoredEvent
	for rows.Next() {
		var e ports.StoredEvent
		var payload string
		if err := rows.Scan(&e.Seq, &payload, &e.Tag, &e.ActorLabel, &e.AgentLabel); err != nil {
			return nil, classify(err)
		}
		e.Payload = []byte(payload)
		out = append(out, e)
	}
	return out, classify(rows.Err())
}
