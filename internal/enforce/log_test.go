package enforce

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/telemetry"
)

// One line when dispatch opens, closes or freezes. Requests and quiet passes in
// between add nothing, and neither does a reading that came late.
func TestDispatchLog(t *testing.T) {
	var logs bytes.Buffer
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return start.Add(time.Duration(s) * time.Second) }
	reading := func(s int, database string) model.Assurance { return model.Assurance{Database: database, At: at(s)} }
	confirmed := func(a model.Assurance, s int) model.Assurance {
		a.CheckpointAt, a.CheckpointSeq = new(at(s)), 9
		return a
	}
	frozen := func(a model.Assurance, s int) model.Assurance { a.FrozenAt = new(at(s)); return a }
	s := &Service{cfg: Config{Gate: evidence.NewGate("a", start, 5)}, log: slog.New(slog.NewTextHandler(&logs, nil))}
	for _, x := range []struct {
		what    string
		reading model.Assurance
		closed  model.Reason
		line    string
	}{
		{"start", reading(1, "a"), model.ReasonAwaitingCheckpoint, `level=WARN msg="dispatch is closed" reason=awaiting_checkpoint`},
		{"request while closed", reading(2, "a"), model.ReasonAwaitingCheckpoint, ""},
		{"first report", confirmed(reading(4, "a"), 3), "", `level=INFO msg="dispatch is open"`},
		{"request while open", confirmed(reading(6, "a"), 3), "", ""},
		{"late reading", reading(2, "a"), model.ReasonAwaitingCheckpoint, ""},
		{"mismatch", frozen(confirmed(reading(8, "a"), 3), 7), model.ReasonDispatchFrozen, `level=ERROR msg="dispatch is closed" reason=dispatch_frozen`},
		{"unfrozen", confirmed(reading(10, "a"), 9), "", `level=INFO msg="dispatch is open"`},
		{"another database with an older clock", confirmed(reading(5, "b"), 3), model.ReasonAwaitingCheckpoint, `level=WARN msg="dispatch is closed" reason=awaiting_checkpoint`},
	} {
		logs.Reset()
		if got := s.closed(x.reading); got != x.closed {
			t.Errorf("%s: closed by %q", x.what, got)
		}
		got := strings.TrimSpace(logs.String())
		if (got == "") != (x.line == "") || !strings.HasSuffix(got, x.line) {
			t.Errorf("%s: logged %q", x.what, got)
		}
	}
}

// wavering is a store with one call. Each transition follows the script: it
// happens, it does not happen, or it is not confirmed.
type wavering struct {
	ports.EnforceStore
	call   model.Call
	script []string
	key    string
	gone   bool
}

type waveringTx struct {
	ports.EnforceTx
	s *wavering
}

func (w *wavering) InTx(ctx context.Context, fn func(context.Context, ports.EnforceTx) error) error {
	step := "commit"
	if len(w.script) > 0 {
		step, w.script = w.script[0], w.script[1:]
	}
	before := w.call
	if step == "swept" { // Recovery was faster.
		w.call.State, w.call.Reason = model.StateUnknown, model.ReasonOutcomeUnknown
	}
	err := fn(ctx, waveringTx{s: w})
	switch {
	case err != nil:
		w.call = before
	case step == "lost":
		w.call, err = before, fmt.Errorf("%w: gone", ports.ErrCommitUncertain)
	case step == "unconfirmed":
		err = fmt.Errorf("%w: gone", ports.ErrCommitUncertain)
	}
	return err
}

func (w *wavering) CallForAgent(context.Context, uuid.UUID, uuid.UUID) (model.Call, error) {
	if w.gone {
		return model.Call{}, ports.ErrNotFound
	}
	return w.call, nil
}

func (w *wavering) StaleDispatches(context.Context, time.Duration, int) ([]model.Call, error) {
	if w.call.State != model.StateDispatching {
		return nil, nil
	}
	return []model.Call{w.call}, nil
}

func (x waveringTx) Transition(_ context.Context, _ uuid.UUID, from, to model.CallState, reason model.Reason, _ *string) (bool, error) {
	if x.s.call.State != from {
		return false, nil
	}
	x.s.call.State, x.s.call.Reason = to, reason
	return true, nil
}

func (x waveringTx) LockHead(context.Context) (model.Head, error) {
	return model.Head{KeyID: x.s.key, Tag: make([]byte, evidence.TagSize), Now: time.Now()}, nil
}

func (waveringTx) AppendEvent(context.Context, []byte, []byte) error { return nil }

// However the commit ends, the log gets exactly one line for a write that
// became unknown, and none for one that did not.
func TestUnknownWriteLog(t *testing.T) {
	unclear := ports.Outcome{Status: ports.OutcomeUnknown}
	signer, err := evidence.NewSigner(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	ledger := evidence.NewWriter(uuid.New(), signer)
	for _, x := range []struct {
		name   string
		script []string
		send   bool // The process still waits for the target.
		answer ports.Outcome
		lines  int
	}{
		{"unclear answer", nil, true, unclear, 1},
		{"unclear answer, first commit lost", []string{"lost"}, true, unclear, 1},
		{"unclear answer, first commit unconfirmed", []string{"unconfirmed"}, true, unclear, 1},
		{"unclear answer, no commit confirmed", []string{"lost", "lost", "unconfirmed"}, true, unclear, 1},
		{"unclear answer, nothing stored", []string{"lost", "lost", "lost"}, true, unclear, 1},
		{"unclear answer after recovery", []string{"swept"}, true, unclear, 0},
		{"clear answer", nil, true, ports.Outcome{Status: ports.OutcomeSucceeded}, 0},
		{"clear answer, nothing stored", []string{"lost", "lost", "lost"}, true, ports.Outcome{Status: ports.OutcomeSucceeded}, 1},
		{"interrupted", nil, false, ports.Outcome{}, 1},
		{"interrupted, first commit lost", []string{"lost"}, false, ports.Outcome{}, 1},
		{"interrupted, first commit unconfirmed", []string{"unconfirmed"}, false, ports.Outcome{}, 1},
	} {
		t.Run(x.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var logs bytes.Buffer
				call := model.Call{ID: uuid.New(), AgentID: uuid.New(), State: model.StateDispatching, Effect: model.Write, Tool: "incident.close", IntegrationSlug: "tickets", DispatchedAt: new(time.Now())}
				store := &wavering{call: call, script: x.script, key: ledger.KeyID()}
				s := &Service{store: store, ledger: ledger, metrics: telemetry.New(), log: slog.New(slog.NewTextHandler(&logs, nil))}
				if x.send {
					s.complete(t.Context(), call, x.answer)
				}
				for range 4 {
					_ = s.Sweep(t.Context(), 0)
				}
				line := `level=WARN msg="the outcome of a write is unknown" call_id=` + call.ID.String() + ` integration=tickets tool=incident.close`
				if n := strings.Count(logs.String(), line); n != x.lines || strings.Count(logs.String(), "is unknown") != n {
					t.Errorf("%d lines, want %d:\n%s", n, x.lines, logs.String())
				}
				if len(s.doubtful) != 0 {
					t.Errorf("%d calls are still in doubt", len(s.doubtful))
				}
			})
		})
	}
}

// A call that is in doubt is forgotten once the database is a copy without it.
// Otherwise every recovery pass would fail until the next start.
func TestDoubtEndsWithTheDatabase(t *testing.T) {
	var logs bytes.Buffer
	store := &wavering{gone: true}
	s := &Service{store: store, metrics: telemetry.New(), log: slog.New(slog.NewTextHandler(&logs, nil))}
	s.doubt(model.Call{ID: uuid.New(), State: model.StateDispatching}, model.Call{ID: uuid.New(), State: model.StateDispatching})
	if err := s.sweepDoubtful(t.Context()); err != nil || len(s.doubtful) != 0 || logs.Len() != 0 {
		t.Errorf("%v, %d calls left, logged %q", err, len(s.doubtful), logs.String())
	}
}
