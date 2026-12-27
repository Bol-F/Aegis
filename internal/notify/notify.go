// Package notify tells people that a review waits for them. It reads the outbox
// that the enforcement core wrote and hands each message to one channel. It
// decides nothing: whatever happens here, a review stays as it is.
package notify

import (
	"context"
	"errors"
	"log/slog"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/telemetry"
)

// Message is what a channel may say about a review. It has no part that decides.
type Message struct {
	Agent, Integration, Tool string
	// Resource was chosen by the agent. A channel must show it as plain text.
	Resource string
	Deadline time.Time
	Left     time.Duration
	// Link opens the review in the console, where people sign in.
	Link string
}

// Channel delivers messages. Send returns nil only if the message arrived. Its
// error is a *Failure.
type Channel interface {
	Send(ctx context.Context, m Message) error
}

// Failure says in fixed words why a message did not arrive. It never holds text
// of the service or an address.
type Failure struct {
	Why string
	// After is how long the service wants no other message. Zero means that it
	// did not say.
	After time.Duration
}

func (f *Failure) Error() string { return f.Why }

const (
	// idle is the pause between two looks into an empty outbox.
	idle = 2 * time.Second
	// pace keeps below 20 messages a minute, which a Telegram group accepts.
	pace = 3100 * time.Millisecond
	// longest bounds the pause after failures, and patience what a service may ask
	// for.
	longest  = time.Minute
	patience = 15 * time.Minute
	// lease covers one attempt and its result.
	lease = 30 * time.Second
	// storage bounds each use of the outbox, and attempt each delivery.
	storage = 5 * time.Second
	attempt = 10 * time.Second
)

// Sender empties the outbox.
type Sender struct {
	outbox  ports.Outbox
	channel Channel
	console string
	metrics *telemetry.Metrics
	log     *slog.Logger

	failures int // in a row
	blind    bool
	// told are messages that arrived although the outbox does not know it yet.
	told map[uuid.UUID]bool
}

// New returns a sender whose messages link to the console at this origin.
func New(outbox ports.Outbox, channel Channel, console string, metrics *telemetry.Metrics, log *slog.Logger) *Sender {
	return &Sender{outbox: outbox, channel: channel, console: console, metrics: metrics, log: log, told: map[uuid.UUID]bool{}}
}

// Run delivers notices until ctx ends.
func (s *Sender) Run(ctx context.Context) {
	for {
		pause := s.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// Step delivers at most one notice and returns the pause before the next one.
func (s *Sender) Step(ctx context.Context) time.Duration {
	n, err := s.next(ctx)
	if ctx.Err() != nil {
		return 0
	}
	if errors.Is(err, ports.ErrNotFound) {
		s.sees(true)
		return idle
	}
	if err != nil {
		s.sees(false)
		return idle
	}
	s.sees(true)
	if s.told[n.Approval] {
		s.settle(ctx, n.Approval)
		return idle
	}
	sendCtx, cancel := context.WithTimeout(ctx, attempt)
	err = s.channel.Send(sendCtx, Message{Agent: n.Agent, Integration: n.Integration, Tool: n.Tool, Resource: n.Resource, Deadline: n.ExpiresAt, Left: n.Left,
		Link: s.console + "/approvals/" + n.Approval.String()})
	cancel()
	if err == nil {
		if s.failures > 0 {
			s.failures = 0
			s.log.Info("notifications arrive again")
		}
		s.told[n.Approval] = true
		s.settle(ctx, n.Approval)
		return pace
	}
	if ctx.Err() != nil {
		return 0 // The process ends. The notice is offered again after its lease.
	}
	return s.failed(ctx, n, err)
}

// next also closes what nobody needs to hear about any more.
func (s *Sender) next(ctx context.Context) (ports.Notice, error) {
	ctx, cancel := context.WithTimeout(ctx, storage)
	defer cancel()
	missed, err := s.outbox.EndNotices(ctx)
	if err != nil {
		return ports.Notice{}, err
	}
	for _, id := range missed {
		if !s.told[id] {
			s.metrics.Count(telemetry.NotificationMissed)
			s.log.Warn("a review ran out and nobody was told", "approval_id", id)
		}
		delete(s.told, id)
	}
	return s.outbox.NextNotice(ctx, lease)
}

// settle records a delivery. Until that works, the notice comes back after its
// lease and is not sent again.
func (s *Sender) settle(ctx context.Context, id uuid.UUID) {
	ctx, cancel := context.WithTimeout(ctx, storage)
	defer cancel()
	err := s.outbox.NoticeSent(ctx, id)
	s.sees(err == nil)
	if err == nil {
		delete(s.told, id)
	}
}

func (s *Sender) failed(ctx context.Context, n ports.Notice, err error) time.Duration {
	s.metrics.Count(telemetry.NotificationFailed)
	why, asked := "the channel failed", time.Duration(0)
	if f, ok := errors.AsType[*Failure](err); ok {
		why, asked = f.Why, min(max(f.After, 0), patience)
	}
	if s.failures++; s.failures == 1 {
		s.log.Warn("a notification did not arrive", "reason", why)
	}
	storeCtx, cancel := context.WithTimeout(ctx, storage)
	defer cancel()
	s.sees(s.outbox.NoticeFailed(storeCtx, n.Approval, max(asked, backoff(n.Attempts))) == nil)
	// One message that a service refuses does not hold up the others for long.
	return max(pace, asked, backoff(s.failures-1))
}

// backoff doubles from two seconds.
func backoff(tries int) time.Duration {
	return min(longest, time.Second<<min(max(tries, 0), 6))
}

// sees says once when the outbox cannot be used, and once when it can again.
func (s *Sender) sees(ok bool) {
	if ok == !s.blind {
		return
	}
	if s.blind = !ok; s.blind {
		s.log.Warn("the outbox of notifications is not available")
	} else {
		s.log.Info("the outbox of notifications is available again")
	}
}
