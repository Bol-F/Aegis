// Package telemetry keeps bounded, redacted operational numbers. It never
// stores identifiers or request content and never influences a decision.
package telemetry

import (
	"maps"
	"slices"
	"sync"
	"time"
)

// Counter names. The set is closed so that callers cannot add labels.
const (
	Unauthenticated     = "unauthenticated"
	InvalidHost         = "invalid_host"
	BodyRefused         = "body_refused"
	RateLimited         = "rate_limited"
	Overloaded          = "overloaded"
	StorageUnavailable  = "storage_unavailable"
	CommitUncertain     = "commit_uncertain"
	PolicyUnavailable   = "policy_unavailable"
	UnexpectedPermit    = "unexpected_permit"
	RejectionNotLogged  = "rejection_not_logged"
	SignInFailed        = "sign_in_failed"
	DispatchRefused     = "dispatch_refused"
	OutcomeUnknown      = "outcome_unknown"
	CompletionUnwritten = "completion_unwritten"
	SweepFailed         = "sweep_failed"
	TokenUnverifiable   = "token_unverifiable"
	NotificationFailed  = "notification_failed"
	NotificationMissed  = "notification_missed"
)

var names = []string{Unauthenticated, InvalidHost, BodyRefused, RateLimited, Overloaded, StorageUnavailable,
	CommitUncertain, PolicyUnavailable, UnexpectedPermit, RejectionNotLogged, SignInFailed, DispatchRefused,
	OutcomeUnknown, CompletionUnwritten, SweepFailed, TokenUnverifiable, NotificationFailed, NotificationMissed}

// window is how many recent samples each latency series keeps.
const window = 2048

// Metrics is safe for concurrent use.
type Metrics struct {
	mu       sync.Mutex
	counters map[string]int64
	gateway  series
	target   series
	total    int64
}

type series struct {
	values []float64
	next   int
}

func (s *series) add(v float64) {
	if len(s.values) < window {
		s.values = append(s.values, v)
		return
	}
	s.values[s.next] = v
	s.next = (s.next + 1) % window
}

// New returns metrics with every counter at zero.
func New() *Metrics {
	m := &Metrics{counters: make(map[string]int64, len(names))}
	for _, n := range names {
		m.counters[n] = 0
	}
	return m
}

// Count adds one to a known counter. Unknown names are ignored.
func (m *Metrics) Count(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.counters[name]; ok {
		m.counters[name]++
	}
}

// Observe records one answered request. target is zero if no target was contacted.
func (m *Metrics) Observe(total, target time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.total++
	m.gateway.add(ms(total - target))
	if target > 0 {
		m.target.add(ms(target))
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Percentiles holds latency in milliseconds.
type Percentiles struct {
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	P99 float64 `json:"p99"`
}

// Snapshot is a consistent copy for the health page.
type Snapshot struct {
	Counters map[string]int64
	Samples  int64
	Gateway  Percentiles
	Target   Percentiles
}

// Snapshot copies the current numbers.
func (m *Metrics) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Snapshot{Counters: maps.Clone(m.counters), Samples: m.total, Gateway: percentiles(m.gateway.values), Target: percentiles(m.target.values)}
}

func percentiles(values []float64) Percentiles {
	if len(values) == 0 {
		return Percentiles{}
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	at := func(p float64) float64 { return sorted[int(p*float64(len(sorted)-1)+0.5)] }
	return Percentiles{P50: at(0.50), P95: at(0.95), P99: at(0.99)}
}
