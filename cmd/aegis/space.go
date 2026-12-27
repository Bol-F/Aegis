package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/Bol-F/Aegis/internal/manage"
)

const spaceInterval = 10 * time.Minute

// space compares the size of the database with what the operator gave it. It
// logs when the database becomes too large, again at each further step, and once
// when it fits again. The size does not shrink after a removal of events, so
// one message alone would be used up long before the disk is full.
type space struct {
	size  func(context.Context) (int64, error)
	limit int64
	log   *slog.Logger
	// step is the percentage of the last message, or zero.
	step int64
}

func (s *space) run(ctx context.Context) {
	tick := time.NewTicker(spaceInterval)
	defer tick.Stop()
	for {
		s.look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *space) look(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	size, err := s.size(ctx)
	if err != nil {
		// An unreachable database has its own messages.
		return
	}
	reached := int64(0)
	if manage.NeedsSpace(size, s.limit) {
		reached = 80
		for _, step := range []int64{90, 95, 100} {
			if size >= s.limit/100*step {
				reached = step
			}
		}
	}
	switch {
	case reached > s.step:
		s.log.Error("the database needs more space soon", "size_mb", size>>20, "space_mb", s.limit>>20)
	case reached == 0 && s.step > 0:
		s.log.Info("the database has enough space again", "size_mb", size>>20, "space_mb", s.limit>>20)
	}
	if reached == 0 || reached > s.step {
		s.step = reached
	}
}
