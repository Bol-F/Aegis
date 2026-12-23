package tickets

import (
	"maps"
	"net/http"
	"slices"
)

const (
	maxRecords     = 1000
	maxHeaderValue = 200
)

// Stats is a snapshot of what the API received. It names headers but repeats
// the values of Idempotency-Key and If-Match only.
type Stats struct {
	Requests    int                      `json:"requests"` // Everything, including refused requests.
	Reads       int                      `json:"reads"`    // Authorized incident reads, also when a fault hides the response.
	Closes      int                      `json:"closes"`   // Authorized close attempts, with or without an effect.
	Effects     int                      `json:"effects"`  // Incidents actually changed.
	Lookups     int                      `json:"lookups"`  // Receipt lookups on the API.
	Refused     int                      `json:"refused"`  // Responses 401 and 403.
	Incidents   map[string]IncidentStats `json:"incidents"`
	Credentials map[string]int           `json:"credentials"` // Requests by credential name: read, write or none.
	Fault       Fault                    `json:"fault"`
	Recent      []RequestRecord          `json:"recent"` // The last 1000 requests, oldest first.
}

// IncidentStats counts the requests and effects of one existing incident.
type IncidentStats struct {
	Reads   int `json:"reads"`
	Closes  int `json:"closes"`
	Effects int `json:"effects"`
}

// RequestRecord describes one request without any credential value.
type RequestRecord struct {
	Route          string    `json:"route"` // The route pattern, or "unmatched".
	IncidentID     string    `json:"incident_id"`
	Credential     string    `json:"credential"`
	Headers        []string  `json:"headers"`
	IdempotencyKey string    `json:"idempotency_key"`
	IfMatch        string    `json:"if_match"`
	Fault          FaultMode `json:"fault"`
	Status         int       `json:"status"` // Zero when the connection was closed instead.
	Effect         bool      `json:"effect"`
}

type counters struct {
	totals  Stats
	records []*RequestRecord
}

func newCounters() counters {
	return counters{totals: Stats{Incidents: map[string]IncidentStats{}, Credentials: map[string]int{}}}
}

func (c *counters) effect(id string) {
	c.totals.Effects++
	in := c.totals.Incidents[id]
	in.Effects++
	c.totals.Incidents[id] = in
}

// Stats returns an independent snapshot.
func (s *Server) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.stats.totals
	out.Incidents = maps.Clone(out.Incidents)
	out.Credentials = maps.Clone(out.Credentials)
	out.Fault = s.fault
	out.Recent = make([]RequestRecord, 0, len(s.stats.records))
	for _, rec := range s.stats.records {
		snapshot := *rec
		snapshot.Headers = slices.Clone(rec.Headers)
		out.Recent = append(out.Recent, snapshot)
	}
	return out
}

// arrive records a request before it is handled, so that a test which has seen
// the response always sees the request too.
func (s *Server) arrive(r *http.Request, pattern, credential string) *RequestRecord {
	if pattern == "" {
		pattern = "unmatched"
	}
	rec := &RequestRecord{
		Route:          pattern,
		Credential:     credential,
		Headers:        slices.Sorted(maps.Keys(r.Header)),
		IdempotencyKey: truncate(r.Header.Get("Idempotency-Key")),
		IfMatch:        truncate(r.Header.Get("If-Match")),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stats.totals.Requests++
	s.stats.totals.Credentials[credential]++
	if len(s.stats.records) == maxRecords {
		s.stats.records = slices.Delete(s.stats.records, 0, 1)
	}
	s.stats.records = append(s.stats.records, rec)
	return rec
}

// begin counts an authorized incident request and takes the pending fault.
func (s *Server) begin(rec *RequestRecord, id string, write bool) FaultMode {
	s.mu.Lock()
	defer s.mu.Unlock()
	if incidentPattern.MatchString(id) {
		rec.IncidentID = id
	}
	_, exists := s.incidents[id]
	in := s.stats.totals.Incidents[id]
	if write {
		s.stats.totals.Closes++
		in.Closes++
	} else {
		s.stats.totals.Reads++
		in.Reads++
	}
	if exists {
		s.stats.totals.Incidents[id] = in
	}
	if s.fault.Count > 0 {
		rec.Fault = s.fault.Mode
		if s.fault.Count--; s.fault.Count == 0 {
			s.fault = Fault{}
		}
	}
	return rec.Fault
}

func (s *Server) countLookup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stats.totals.Lookups++
}

func (s *Server) finish(rec *RequestRecord, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.Status = status
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		s.stats.totals.Refused++
	}
}

func (s *Server) markEffect(rec *RequestRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.Effect = true
}

func truncate(v string) string {
	if len(v) > maxHeaderValue {
		return v[:maxHeaderValue]
	}
	return v
}
