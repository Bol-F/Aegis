package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/Bol-F/Aegis/internal/manage"
)

const spaceInterval = 10 * time.Minute

// space compares the size of the database with what the operator gave it. It
// logs once when the database becomes too large and once when it fits again.
type space struct {
	size  func(context.Context) (int64, error)
	limit int64
	log   *slog.Logger
	full  bool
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
	full := manage.NeedsSpace(size, s.limit)
	switch {
	case full && !s.full:
		s.log.Error("the database needs more space soon", "size_mb", size>>20, "space_mb", s.limit>>20)
	case !full && s.full:
		s.log.Info("the database has enough space again", "size_mb", size>>20, "space_mb", s.limit>>20)
	}
	s.full = full
}
