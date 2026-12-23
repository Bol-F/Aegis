package evidence

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/Bol-F/Aegis/internal/model"
)

// Random histories of one process: time passes, reports arrive, and the
// database is replaced by an older copy or by one with another clock. Whatever
// happened, an open gate means that the newest visible report is younger than
// the start and every replacement that the gate saw, and covers the start.
func TestGateHistory(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	opened := 0
	for seed := range uint64(2000) {
		r := rand.New(rand.NewPCG(seed, 7))
		now, database := start, 0
		seq := int64(r.IntN(50))
		g := NewGate("0", now, seq)
		a := model.Assurance{Database: "0", At: now}
		if r.IntN(2) == 0 {
			a.CheckpointAt, a.CheckpointSeq = model.Ptr(now.Add(-time.Minute)), seq
		}
		fresh, covers := false, false
		for range 30 {
			now = now.Add(time.Duration(1+r.IntN(60)) * time.Second)
			switch r.IntN(5) {
			case 0: // The verifier confirms something, perhaps an older position.
				position := int64(r.IntN(100))
				a.CheckpointAt, a.CheckpointSeq = model.Ptr(now), position
				fresh, covers = true, database > 0 || position >= seq
			case 1: // Another database, whose clock may differ by a minute.
				database++
				a.Database = string(rune('a' + database))
				now = now.Add(time.Duration(r.IntN(120)-60) * time.Second)
				fresh = false
				a.At = now
				g.Observe(a)
			}
			a.At = now
			if g.Closed(a) == "" {
				opened++
				if !fresh || !covers {
					t.Fatalf("seed %d: open without a new report: %+v", seed, a)
				}
			}
			frozen := a
			frozen.FrozenAt = &now
			if g.Closed(frozen) != model.ReasonDispatchFrozen {
				t.Fatalf("seed %d: a freeze does not close the gate", seed)
			}
		}
	}
	if opened < 1000 {
		t.Errorf("the gate opened only %d times, so this shows little", opened)
	}
	var none *Gate
	if none.Closed(model.Assurance{}) != "" || none.Closed(model.Assurance{FrozenAt: &start}) != model.ReasonDispatchFrozen || !none.Since().IsZero() {
		t.Error("an installation without checkpoints")
	}
}
