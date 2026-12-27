package postgres

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"strconv"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/model"
)

// Recovery ends all authority that a restored copy of the database holds. The
// copy cannot tell what was revoked, used or changed after it was made.
type Recovery struct {
	// EndSeq and EndTag are the end of the copy whose chain was checked.
	EndSeq int64
	EndTag []byte
	// ConfirmedSeq and ConfirmedTag are the position that the verifier confirmed
	// last. Without them its saved position is lost too.
	ConfirmedSeq int64
	ConfirmedTag []byte
	// Cause ends the open reviews.
	Cause string
	// Connector offers nothing. Every integration gets it.
	Connector string
	// Policy returns the document without rules that keeps the name of the policy.
	Policy func(id string) (content []byte, digest, schema string, err error)
	// Commit stores the result. Without it everything is undone and only counted.
	Commit bool
}

// Recovered counts what a recovery ended.
type Recovered struct {
	// EndAt is the time of the last event in the copy.
	EndAt                                                    string
	Agents, Clients, Integrations, People, Reviews, Sessions int
	// Policy is the new active revision, or zero if the active one had no rule.
	Policy int
	// Tag is the signature of the event that records the recovery.
	Tag string
}

// ErrMoved says that the ledger is not the one that was checked.
var ErrMoved = errors.New("the ledger grew or changed after the check, stop every gateway and start again")

// frozenByRecovery is the recorded cause of the freeze.
const frozenByRecovery = "ledger_restored"

var errLook = errors.New("nothing is stored")

// Recover withdraws the authority in one transaction and closes dispatch. The
// verifier must confirm the ledger from this event on before it opens again.
func (s OwnerStore) Recover(ctx context.Context, in Recovery, record Append) (out Recovered, err error) {
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockConfiguration(ctx, tx, s.known); err != nil {
			return err
		}
		l := ledger{tx}
		head, err := l.LockHead(ctx)
		if err != nil {
			return err
		}
		if head.Seq != in.EndSeq || !bytes.Equal(head.Tag, in.EndTag) {
			return ErrMoved
		}
		if err := tx.QueryRow(ctx, `SELECT at FROM aegis.events WHERE seq = $1`, head.Seq).Scan(&out.EndAt); err != nil {
			return err
		}
		if out, err = recoverAll(ctx, l, in, out, record); err == nil && !in.Commit {
			err = errLook
		}
		return err
	})
	if errors.Is(err, errLook) {
		err = nil
	}
	return out, err
}

func recoverAll(ctx context.Context, l ledger, in Recovery, out Recovered, record Append) (Recovered, error) {
	a := applier{tx: l, record: func(e model.Event) error {
		if !in.Commit {
			// A signature of something that did not happen could be stolen.
			return nil
		}
		e.ActorType = model.ActorOffline
		return record(ctx, l, e)
	}}
	sessions, err := l.Exec(ctx, `UPDATE aegis.sessions SET revoked_at = clock_timestamp() WHERE revoked_at IS NULL`)
	if err != nil {
		return out, err
	}
	out.Sessions = int(sessions.RowsAffected())
	summary := map[string]any{"restored_seq": strconv.FormatInt(in.EndSeq, 10), "sessions": out.Sessions}
	if in.ConfirmedTag != nil {
		summary[model.SummaryConfirmedSeq], summary[model.SummaryConfirmedTag] = strconv.FormatInt(in.ConfirmedSeq, 10), hex.EncodeToString(in.ConfirmedTag)
	}
	if err := a.record(model.Event{Kind: model.KindLedgerRecovered, SafeSummary: summary}); err != nil {
		return out, err
	}
	head, err := l.LockHead(ctx)
	if err != nil {
		return out, err
	}
	out.Tag = hex.EncodeToString(head.Tag)

	// A restored report can carry a time ahead of the clock. It would stay the
	// newest one until then, so no confirmation could open dispatch.
	if _, err := l.Exec(ctx, `UPDATE aegis.checkpoints SET reported_at = clock_timestamp() WHERE reported_at > clock_timestamp()`); err != nil {
		return out, err
	}
	if _, err := l.Exec(ctx, `UPDATE aegis.tenants SET frozen_reason = $1, frozen_at = clock_timestamp()`, frozenByRecovery); err != nil {
		return out, err
	}
	if err := a.record(model.Event{Kind: model.KindDispatchFrozen, SafeSummary: map[string]any{"cause": frozenByRecovery}}); err != nil {
		return out, err
	}
	for _, step := range []struct {
		count *int
		run   func(context.Context, applier, Recovery) (int, error)
	}{{&out.Reviews, func(ctx context.Context, a applier, in Recovery) (int, error) { return endReviews(ctx, a, in.Cause) }}, {&out.Agents, disableAgents}, {&out.Clients, revokeClients}, {&out.People, disablePeople},
		{&out.Integrations, disconnect}, {&out.Policy, emptyPolicy}} {
		if *step.count, err = step.run(ctx, a, in); err != nil {
			return out, err
		}
	}
	return out, nil
}

// endReviews closes every open review for one cause.
func endReviews(ctx context.Context, a applier, cause string) (int, error) {
	rows, err := a.tx.Query(ctx, `SELECT call_id FROM aegis.approvals WHERE state IN ('pending', 'approved') ORDER BY created_at, id`)
	if err != nil {
		return 0, err
	}
	calls, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	t := &enforceTx{ledger: ledger{a.tx}}
	for _, id := range calls {
		call, r, err := t.LockReview(ctx, id)
		if err != nil {
			return 0, err
		}
		if ended, err := t.EndReview(ctx, r, model.ApprovalInvalidated); err != nil || !ended {
			return 0, errors.Join(err, errors.New("an open review did not change"))
		}
		if moved, err := t.Transition(ctx, id, call.State, model.StateInvalidated, model.ReasonApprovalInvalidated, nil); err != nil || !moved {
			return 0, errors.Join(err, errors.New("the call of an open review did not change"))
		}
		call.State, call.Reason = model.StateInvalidated, model.ReasonApprovalInvalidated
		e := call.Event(model.KindApprovalInvalidated)
		e.SafeSummary[model.SummaryCause] = cause
		if err := a.record(e); err != nil {
			return 0, err
		}
	}
	return len(calls), nil
}

// disableAgents also raises the epoch. Enabling an agent again then revives
// neither a token that was replaced nor a review.
func disableAgents(ctx context.Context, a applier, _ Recovery) (int, error) {
	return each(ctx, a, `UPDATE aegis.agents SET status = 'disabled', epoch = epoch + 1, version = version + 1 RETURNING id, epoch::text, ''`,
		func(id uuid.UUID, epoch, _ string) (model.Event, error) {
			n, err := strconv.Atoi(epoch)
			return model.Event{Kind: model.KindAgentDisabled, AgentID: &id, SafeSummary: map[string]any{"epoch": n}}, err
		})
}

func revokeClients(ctx context.Context, a applier, _ Recovery) (int, error) {
	return each(ctx, a, `UPDATE aegis.workload_bindings SET status = 'revoked', not_before = greatest(not_before, clock_timestamp())
		WHERE status = 'active' RETURNING agent_id, id::text, client_id`,
		func(agent uuid.UUID, id, client string) (model.Event, error) {
			return model.Event{Kind: model.KindWorkloadBound, AgentID: &agent, SafeSummary: map[string]any{"binding_id": id, "client_id": client, "status": "revoked"}}, nil
		})
}

func disablePeople(ctx context.Context, a applier, _ Recovery) (int, error) {
	return each(ctx, a, `UPDATE aegis.people SET status = 'disabled' WHERE status = 'active' RETURNING id, '', ''`,
		func(id uuid.UUID, _, _ string) (model.Event, error) {
			return model.Event{Kind: model.KindMembershipChanged, SafeSummary: map[string]any{"person_id": id.String(), "change": "status", "status": "disabled"}}, nil
		})
}

// each runs one change of many records and records an event for each of them.
func each(ctx context.Context, a applier, sql string, event func(id uuid.UUID, first, second string) (model.Event, error)) (int, error) {
	rows, err := a.tx.Query(ctx, sql)
	if err != nil {
		return 0, err
	}
	var events []model.Event
	var id uuid.UUID
	var first, second string
	if _, err := pgx.ForEachRow(rows, []any{&id, &first, &second}, func() error {
		e, err := event(id, first, second)
		events = append(events, e)
		return err
	}); err != nil {
		return 0, err
	}
	for _, e := range events {
		if err := a.record(e); err != nil {
			return 0, err
		}
	}
	return len(events), nil
}

// disconnect gives every integration a revision that offers nothing. Aegis no
// longer knows which writes it sent, so it must not send one before the
// operator has looked at the target.
func disconnect(ctx context.Context, a applier, in Recovery) (int, error) {
	rows, err := a.tx.Query(ctx, `SELECT i.slug, r.target_ref, r.target_label FROM aegis.integrations i
		JOIN aegis.integration_revisions r ON r.tenant_id = i.tenant_id AND r.integration_id = i.id AND r.revision = i.active_revision ORDER BY i.slug`)
	if err != nil {
		return 0, err
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (i IntegrationState, err error) {
		return i, row.Scan(&i.Slug, &i.TargetRef, &i.TargetLabel)
	})
	if err != nil {
		return 0, err
	}
	for _, i := range found {
		i.Connector, i.NoTools = in.Connector, true
		if err := a.integration(ctx, i); err != nil {
			return 0, err
		}
	}
	return len(a.done), nil
}

// emptyPolicy makes a revision without rules active.
func emptyPolicy(ctx context.Context, a applier, in Recovery) (now int, err error) {
	var id string
	var rules int
	if err := a.tx.QueryRow(ctx, `SELECT p.policy_id, p.rule_count, (SELECT max(revision) FROM aegis.policies)
		FROM aegis.policies p JOIN aegis.tenants t ON t.id = p.tenant_id AND t.active_policy_revision = p.revision`).Scan(&id, &rules, &now); err != nil {
		return 0, err
	}
	if rules == 0 {
		return 0, nil
	}
	content, digest, schema, err := in.Policy(id)
	if err != nil {
		return 0, err
	}
	now++
	if _, err := a.tx.Exec(ctx, `INSERT INTO aegis.policies (tenant_id, revision, policy_id, schema, content, digest, rule_count)
		VALUES (aegis.current_tenant(), $1, $2, $3, $4, $5, 0)`, now, id, schema, string(content), digest); err != nil {
		return 0, err
	}
	if _, err := a.tx.Exec(ctx, `SELECT aegis.activate_policy($1)`, now); err != nil {
		return 0, err
	}
	return now, a.record(model.Event{Kind: model.KindPolicyPublished, PolicyRevision: &now, PolicyDigest: &digest, SafeSummary: map[string]any{"rule_count": 0}})
}
