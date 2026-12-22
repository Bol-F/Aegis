package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"
	"uuid"
)

// sample is one answered request.
type sample struct {
	kind string // The outcome as "state reason".
	took time.Duration
}

// runLoad sends calls at a fixed rate, whether or not earlier ones have
// returned. Four of five are permitted reads and one is a denied close. It
// fails if any call has another outcome.
func runLoad(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("load", flag.ContinueOnError)
	gateway := set.String("gateway", "", "origin of the agent interface")
	tokenFile := set.String("token-file", "", "file with the agent's token")
	rate := set.Int("rate", 9, "calls per second, below the agent's quota of 10")
	period := set.Duration("for", 10*time.Minute, "how long to measure")
	warmup := set.Duration("warmup", 5*time.Second, "how long to send before measuring")
	via := routes{}
	set.Var(via, "connect-to", "public-host:port=container:port, repeatable")
	if err := parse(set, args, stderr, "gateway", "token-file"); err != nil {
		return err
	}
	if *rate < 1 || *rate > 1000 || *period <= 0 || *warmup < 0 {
		return fmt.Errorf("%w: use a rate from 1 to 1000 and positive durations", errUsage)
	}
	base, err := origin(*gateway)
	if err != nil {
		return err
	}
	token, err := readSecret(*tokenFile)
	if err != nil {
		return err
	}
	client := via.client()
	var mu sync.Mutex
	var samples []sample
	var wait sync.WaitGroup
	call := func(n int, measured bool) {
		body := map[string]any{"integration_id": labTickets, "tool": "incident.get", "arguments": map[string]any{"incident_id": "INC-1042"}}
		if n%5 == 4 {
			body = map[string]any{"integration_id": labTickets, "tool": "incident.close",
				"arguments": map[string]any{"incident_id": "INC-1042", "expected_version": 7, "resolution": "resolved"}}
		}
		begin := time.Now()
		a, err := send(ctx, client, http.MethodPost, base+"/v1/calls", body,
			map[string]string{"Authorization": "Bearer " + token, "Idempotency-Key": uuid.New().String()})
		s := sample{kind: "no answer", took: time.Since(begin)}
		if err == nil {
			s.kind = fmt.Sprintf("%d %s %s", a.status, a.text("state"), a.text("reason"))
		}
		if measured {
			mu.Lock()
			samples = append(samples, s)
			mu.Unlock()
		}
	}
	fmt.Fprintf(stdout, "%d calls per second for %s after %s of warmup\n", *rate, *period, *warmup)
	begin := time.Now()
	ticker := time.NewTicker(time.Second / time.Duration(*rate))
	defer ticker.Stop()
	for n := 0; time.Since(begin) < *warmup+*period; n++ {
		wait.Go(func() { call(n, time.Since(begin) >= *warmup) })
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	wait.Wait()
	return report(stdout, samples)
}

func report(stdout io.Writer, samples []sample) error {
	expected := []string{"200 succeeded completed", "403 denied close_forbidden"}
	groups := map[string][]time.Duration{}
	for _, s := range samples {
		groups[s.kind] = append(groups[s.kind], s.took)
	}
	failed := 0
	fmt.Fprintf(stdout, "%-36s %7s %9s %9s %9s\n", "outcome", "calls", "p50 ms", "p95 ms", "p99 ms")
	for _, kind := range slices.Sorted(maps.Keys(groups)) {
		took := groups[kind]
		slices.Sort(took)
		at := func(p float64) float64 { return float64(took[int(p*float64(len(took)-1)+0.5)].Microseconds()) / 1000 }
		fmt.Fprintf(stdout, "%-36s %7d %9.1f %9.1f %9.1f\n", kind, len(took), at(0.50), at(0.95), at(0.99))
		if !slices.Contains(expected, kind) {
			failed += len(took)
		}
	}
	if len(samples) == 0 {
		return errors.New("nothing was measured")
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d calls had an unexpected outcome", failed, len(samples))
	}
	return nil
}
