package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

// readiness shares one check between all callers, so a flood of probes costs
// one query per second. While a check runs, the others get the last result.
type readiness struct {
	check func(context.Context) error

	mu      sync.Mutex
	running bool
	at      time.Time
	err     error
}

func (r *readiness) get(ctx context.Context) error {
	r.mu.Lock()
	if r.running || time.Since(r.at) < readyFor {
		defer r.mu.Unlock()
		if r.at.IsZero() {
			return errors.New("the first check is still running")
		}
		return r.err
	}
	r.running = true
	r.mu.Unlock()
	// A caller who leaves must not spoil the result for the others.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	err := r.check(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running, r.at, r.err = false, time.Now(), err
	return err
}
