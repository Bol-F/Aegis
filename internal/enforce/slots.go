package enforce

import (
	"sync"
	"uuid"
)

// slots bounds how many target requests may be active, in total and for one
// agent. A target can hold a request for seconds, so without the second limit
// one agent could keep every other agent from its target.
type slots struct {
	mu    sync.Mutex
	free  int
	share int
	held  map[uuid.UUID]int
}

func newSlots(n int) *slots {
	return &slots{free: n, share: (n + 1) / 2, held: map[uuid.UUID]int{}}
}

// take returns false instead of waiting.
func (s *slots) take(agent uuid.UUID) (release func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.free == 0 || s.held[agent] >= s.share {
		return nil, false
	}
	s.free--
	s.held[agent]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.free++
		if s.held[agent]--; s.held[agent] == 0 {
			delete(s.held, agent)
		}
	}, true
}
