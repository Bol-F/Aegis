// Package tickets is a synthetic in-memory ticket service for tests and the
// local lab. It implements the target contract that Aegis expects: a versioned
// read, one conditional and idempotent close, and receipts that outlive a lost
// response. Production packages must never import it.
//
// The first well-formed close under an idempotency key binds the key to its
// incident, If-Match and resolution, whether the close was applied or refused
// with 404 or 412. An identical request repeats that outcome, even if the
// incident has changed since. A different request gets 409. A request that a
// fault stops before it is processed binds nothing.
//
// All state is in memory. Restarting the service loses its receipts.
package tickets

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Incident statuses.
const (
	StatusOpen   = "open"
	StatusClosed = "closed"
)

// Names under which Stats reports the credential a request carried.
const (
	CredentialRead  = "read"
	CredentialWrite = "write"
	CredentialNone  = "none"
)

const (
	minTokenLength  = 16
	maxVersion      = 1<<31 - 2
	maxTitle        = 1 << 10
	maxNote         = 8 << 10
	maxIncidents    = 1000
	maxOperations   = 10_000
	maxFaultCount   = 1000
	defaultHold     = 10 * time.Second
	defaultRedirect = "https://redirect-target.invalid/"
)

var (
	incidentPattern  = regexp.MustCompile(`^INC-[0-9]{1,10}$`)
	operationPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

// Incident is one synthetic ticket. Title and ReporterNote stand for text that
// an outsider wrote. Callers must drop them.
type Incident struct {
	ID           string `json:"incident_id"`
	Version      int64  `json:"version"`
	Status       string `json:"status"`
	Title        string `json:"title"`
	ReporterNote string `json:"reporter_note"`
}

// Receipt proves that one operation changed one incident.
type Receipt struct {
	Ref        string `json:"receipt_ref"`
	IncidentID string `json:"incident_id"`
	Version    int64  `json:"version"`
	Effect     string `json:"effect"`
}

// FaultMode names a failure that the API can simulate.
type FaultMode string

// Faults apply to authorized incident reads and closes, never to receipt
// lookups. FaultMalformed, FaultWrongID and FaultOversize process the request
// first, so a close has really happened when its response is unusable.
// FaultHTTP500 and FaultRedirect have no effect.
const (
	FaultNone         FaultMode = ""
	FaultDropBefore   FaultMode = "drop_before" // Close the connection before any effect.
	FaultDropAfter    FaultMode = "drop_after"  // Apply the effect, then close the connection.
	FaultTimeout      FaultMode = "timeout"     // Hold, then continue only if the client is still there.
	FaultHTTP500      FaultMode = "http_500"
	FaultHTTP500After FaultMode = "http_500_after" // Apply the effect, then report a server error.
	FaultMalformed    FaultMode = "malformed"      // Cut the JSON body short.
	FaultWrongID      FaultMode = "wrong_id"       // Describe another incident.
	FaultOversize     FaultMode = "oversize"       // Send valid JSON over 64 KiB.
	FaultRedirect     FaultMode = "redirect"       // 302 to Options.RedirectURL.
)

var faultModes = []FaultMode{
	FaultDropBefore, FaultDropAfter, FaultTimeout, FaultHTTP500, FaultHTTP500After,
	FaultMalformed, FaultWrongID, FaultOversize, FaultRedirect,
}

// Options configures New. Both tokens are required and must differ.
type Options struct {
	ReadToken   string
	WriteToken  string
	Incidents   []Incident    // Nil selects DefaultIncidents.
	FaultHold   time.Duration // How long FaultTimeout holds. Zero selects ten seconds.
	RedirectURL string        // FaultRedirect target. Empty selects an unresolvable name.
	HumanHosts  []string      // Host values that Human accepts. Empty selects localhost and 127.0.0.1 with the listen port.
	Logger      *slog.Logger  // Nil discards request logs.
}

// Server holds the ticket state. Use New.
type Server struct {
	readDigest  [sha256.Size]byte
	writeDigest [sha256.Size]byte
	seed        []Incident
	hold        time.Duration
	redirectURL string
	humanHosts  []string
	log         *slog.Logger

	mu         sync.Mutex
	incidents  map[string]Incident
	operations map[string]operation
	noEffect   []string // Operation IDs seen or looked up without an effect.
	fault      Fault
	stats      counters
}

// Fault is a failure mode and the number of requests that will still meet it.
type Fault struct {
	Mode  FaultMode `json:"mode"`
	Count int       `json:"count"`
}

type operation struct {
	key        string
	order      int
	incidentID string
	ifMatch    string
	resolution string
	receipt    Receipt
	refusal    *apiError // The stored outcome of a close without an effect.
}

// New returns a seeded service.
func New(opts Options) (*Server, error) {
	if len(opts.ReadToken) < minTokenLength || len(opts.WriteToken) < minTokenLength {
		return nil, fmt.Errorf("tickets: both tokens need at least %d characters", minTokenLength)
	}
	if opts.ReadToken == opts.WriteToken {
		return nil, errors.New("tickets: the read and write tokens must differ")
	}
	if opts.FaultHold < 0 {
		return nil, errors.New("tickets: negative fault hold")
	}
	s := &Server{
		readDigest:  sha256.Sum256([]byte(opts.ReadToken)),
		writeDigest: sha256.Sum256([]byte(opts.WriteToken)),
		seed:        slices.Clone(opts.Incidents),
		hold:        opts.FaultHold,
		redirectURL: opts.RedirectURL,
		humanHosts:  slices.Clone(opts.HumanHosts),
		log:         opts.Logger,
	}
	if opts.Incidents == nil {
		s.seed = DefaultIncidents()
	}
	if s.hold == 0 {
		s.hold = defaultHold
	}
	if s.redirectURL == "" {
		s.redirectURL = defaultRedirect
	}
	if u, err := url.Parse(s.redirectURL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("tickets: the redirect URL must be an absolute HTTP URL")
	}
	for _, host := range s.humanHosts {
		if u, err := url.Parse("http://" + host); err != nil || host == "" || u.Host != host {
			return nil, errors.New("tickets: every human host must be a host name with an optional port")
		}
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if err := s.Reset(); err != nil {
		return nil, err
	}
	return s, nil
}

// Seed adds or replaces incidents. Receipts, faults and statistics stay.
func (s *Server) Seed(incidents ...Incident) error {
	if err := validate(incidents); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fresh := 0
	for _, in := range incidents {
		if _, ok := s.incidents[in.ID]; !ok {
			fresh++
		}
	}
	if len(s.incidents)+fresh > maxIncidents {
		return errors.New("tickets: too many incidents")
	}
	for _, in := range incidents {
		s.incidents[in.ID] = in
	}
	return nil
}

// Reset clears receipts, faults and statistics and replaces every incident.
// Without arguments it restores the incidents given to New.
func (s *Server) Reset(incidents ...Incident) error {
	if len(incidents) == 0 {
		incidents = s.seed
	}
	if err := validate(incidents); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.incidents = make(map[string]Incident, len(incidents))
	for _, in := range incidents {
		s.incidents[in.ID] = in
	}
	s.operations = map[string]operation{}
	s.noEffect = nil
	s.fault = Fault{}
	s.stats = newCounters()
	return nil
}

// SetFault makes the next count incident requests fail in the given mode. It
// replaces an earlier fault. FaultNone or a zero count clears it.
func (s *Server) SetFault(mode FaultMode, count int) error {
	if mode == FaultNone {
		count = 0
	} else if !slices.Contains(faultModes, mode) {
		return errors.New("tickets: unknown fault mode")
	}
	if count < 0 || count > maxFaultCount {
		return fmt.Errorf("tickets: the fault count must be between 0 and %d", maxFaultCount)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if count == 0 {
		mode = FaultNone
	}
	s.fault = Fault{Mode: mode, Count: count}
	return nil
}

// Incident returns the current state of one incident.
func (s *Server) Incident(id string) (Incident, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.incidents[id]
	return in, ok
}

// Receipt returns the receipt stored under an operation ID.
func (s *Server) Receipt(operationID string) (Receipt, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applied(operationID)
}

// applied returns the receipt of an operation that had an effect. The caller
// holds the lock.
func (s *Server) applied(key string) (Receipt, bool) {
	op, ok := s.operations[key]
	return op.receipt, ok && op.refusal == nil
}

func validate(incidents []Incident) error {
	if len(incidents) > maxIncidents {
		return errors.New("tickets: too many incidents")
	}
	seen := make(map[string]bool, len(incidents))
	for i, in := range incidents {
		switch {
		case !incidentPattern.MatchString(in.ID):
			return fmt.Errorf("tickets: incident %d has an invalid ID", i)
		case seen[in.ID]:
			return fmt.Errorf("tickets: incident %d repeats an ID", i)
		case in.Version < 1 || in.Version > maxVersion:
			return fmt.Errorf("tickets: incident %d has an invalid version", i)
		case in.Status != StatusOpen && in.Status != StatusClosed:
			return fmt.Errorf("tickets: incident %d has an invalid status", i)
		case len(in.Title) > maxTitle || len(in.ReporterNote) > maxNote:
			return fmt.Errorf("tickets: incident %d has too much text", i)
		}
		seen[in.ID] = true
	}
	return nil
}

func etag(version int64) string {
	return `"` + strconv.FormatInt(version, 10) + `"`
}

// closeIncident decides one close or repeats the outcome of an identical one.
// The lock covers the comparison, the change and the stored outcome together.
func (s *Server) closeIncident(key, id, ifMatch, resolution string) (Receipt, bool, *apiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if op, ok := s.operations[key]; ok {
		if op.incidentID != id || op.ifMatch != ifMatch || op.resolution != resolution {
			return Receipt{}, false, &apiError{http.StatusConflict, "idempotency_mismatch"}
		}
		return op.receipt, false, op.refusal
	}
	if len(s.operations) >= maxOperations {
		return Receipt{}, false, &apiError{http.StatusInsufficientStorage, "receipts_full"}
	}
	op := operation{key: key, order: len(s.operations), incidentID: id, ifMatch: ifMatch, resolution: resolution}
	in, ok := s.incidents[id]
	switch {
	case !ok:
		op.refusal = &apiError{http.StatusNotFound, "not_found"}
	case in.Status != StatusOpen || ifMatch != etag(in.Version):
		op.refusal = &apiError{http.StatusPreconditionFailed, "version_conflict"}
	default:
		in.Version++
		in.Status = StatusClosed
		s.incidents[id] = in
		op.receipt = Receipt{Ref: "rcpt-" + randomHex(), IncidentID: id, Version: in.Version, Effect: StatusClosed}
		s.stats.effect(id)
	}
	if op.refusal != nil {
		s.noteNoEffect(key)
	}
	s.operations[key] = op
	return op.receipt, op.refusal == nil, op.refusal
}

// noteNoEffect remembers an operation so that a person can look it up later.
// The caller holds the lock.
func (s *Server) noteNoEffect(key string) {
	if operationPattern.MatchString(key) && len(s.noEffect) < maxOperations && !slices.Contains(s.noEffect, key) {
		s.noEffect = append(s.noEffect, key)
	}
}

// lookup returns the receipt for an operation, or a stable reference saying
// that the service recorded no effect for it.
func (s *Server) lookup(key string) (Receipt, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if receipt, ok := s.applied(key); ok {
		return receipt, "", true
	}
	s.noteNoEffect(key)
	return Receipt{}, lookupRef(key), false
}

func lookupRef(key string) string {
	sum := sha256.Sum256([]byte("aegis.lab.lookup.v1\x00" + key))
	return "none-" + hex.EncodeToString(sum[:8])
}

func randomHex() string {
	var b [8]byte
	rand.Read(b[:]) // Never returns an error; it stops the process instead.
	return hex.EncodeToString(b[:])
}
