package ports

import (
	"context"
	"time"
	"uuid"
)

// Notice is a new review that nobody was told about yet.
type Notice struct {
	Approval                           uuid.UUID
	Agent, Integration, Tool, Resource string
	ExpiresAt                          time.Time
	// Left is the time until then on the clock of the database.
	Left     time.Duration
	Attempts int
}

// Outbox holds the notices that the enforcement core wrote together with their
// reviews. No method changes a review.
type Outbox interface {
	// EndNotices closes every notice whose review is not open any more. It returns
	// the reviews that ran out before anybody was told.
	EndNotices(ctx context.Context) (missed []uuid.UUID, err error)
	// NextNotice hands out the due notice with the soonest deadline and keeps it
	// from others for the lease. It returns ErrNotFound if none is due.
	NextNotice(ctx context.Context, lease time.Duration) (Notice, error)
	NoticeSent(ctx context.Context, approval uuid.UUID) error
	// NoticeFailed offers the notice again after a pause.
	NoticeFailed(ctx context.Context, approval uuid.UUID, pause time.Duration) error
}
