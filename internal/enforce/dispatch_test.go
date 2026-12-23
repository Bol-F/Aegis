package enforce

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// absent is a store in which no reservation is ever found.
type absent struct{ ports.EnforceStore }

func (absent) InTx(context.Context, func(context.Context, ports.EnforceTx) error) error { return nil }

// A commit that never took effect leaves nothing to withdraw. Recovery looks for
// it as long as it may still appear, and then forgets it.
func TestForgottenReservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Service{store: absent{}, log: slog.New(slog.DiscardHandler)}
		at := time.Now()
		s.withdraw(t.Context(), model.Call{ID: uuid.New(), DispatchedAt: &at})
		passes := 0
		for ; len(s.unsent) > 0 && passes < 100; passes++ {
			time.Sleep(SweepInterval)
			if err := s.sweepUnsent(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if waited := time.Since(at); waited != staleAfter {
			t.Errorf("forgotten after %s and %d passes", waited, passes)
		}
	})
}
