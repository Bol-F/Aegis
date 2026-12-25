package enforce

import (
	"sync"
	"time"

	"github.com/Bol-F/Aegis/internal/model"
)

// door remembers whether dispatch was open, so that the log gets one line when
// that changes and not one for each request.
type door struct {
	mu       sync.Mutex
	known    bool
	closed   model.Reason
	database string
	at       time.Time
}

// turned takes in one reading and tells whether it differs from the last one. A
// reading that a newer one has overtaken says nothing.
func (d *door) turned(a model.Assurance, closed model.Reason) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.known && a.Database == d.database && a.At.Before(d.at) {
		return false
	}
	changed := !d.known || closed != d.closed
	d.known, d.closed, d.database, d.at = true, closed, a.Database, a.At
	return changed
}
