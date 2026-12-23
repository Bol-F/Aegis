package evidence

import (
	"sync"
	"time"

	"github.com/Bol-F/Aegis/internal/model"
)

// Gate keeps dispatch closed after a start until the verifier has confirmed
// the ledger as it was then. A restored backup therefore cannot revive grants
// that were already used. A nil Gate means that checkpoints are not required.
//
// The gate also closes if the database was replaced or restarted under this
// process, because it may then be an older copy.
type Gate struct {
	mu       sync.Mutex
	database string
	since    time.Time
	seq      int64
}

// NewGate returns a gate for a ledger that ends at seq.
func NewGate(database string, since time.Time, seq int64) *Gate {
	return &Gate{database: database, since: since, seq: seq}
}

// Closed returns why nothing may be dispatched, or an empty reason.
func (g *Gate) Closed(a model.Assurance) model.Reason {
	waiting := g.waiting(a)
	switch {
	case a.FrozenAt != nil:
		return model.ReasonDispatchFrozen
	case waiting:
		return model.ReasonAwaitingCheckpoint
	}
	return ""
}

// Observe takes in a reading that decides nothing about dispatch.
func (g *Gate) Observe(a model.Assurance) { g.waiting(a) }

func (g *Gate) waiting(a model.Assurance) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if a.Database != g.database {
		// A copy brings times from another server, whose clock may be ahead.
		for _, t := range []*time.Time{&g.since, a.CheckpointAt} {
			if t != nil && t.After(a.At) {
				a.At = *t
			}
		}
		g.database, g.since, g.seq = a.Database, a.At, 0
	}
	return a.CheckpointAt == nil || !a.CheckpointAt.After(g.since) || a.CheckpointSeq < g.seq
}

// Since is when the gate closed. It is zero without a gate.
func (g *Gate) Since() time.Time {
	if g == nil {
		return time.Time{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.since
}
