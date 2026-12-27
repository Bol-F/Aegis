package evidence

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Formats of the offline files.
const (
	ExportFormat = "aegis.export.v1"
	HeadFormat   = "aegis.head.v1"
)

// Manifest is the first line of an export.
type Manifest struct {
	Format      string    `json:"format"`
	TenantID    uuid.UUID `json:"tenant_id"`
	FirstSeq    string    `json:"first_seq"`
	LastSeq     string    `json:"last_seq"`
	PreviousTag string    `json:"previous_tag"`
	ExportedAt  string    `json:"exported_at"`
}

// SavedHead is a position that the operator keeps outside the database.
type SavedHead struct {
	Format   string    `json:"format"`
	TenantID uuid.UUID `json:"tenant_id"`
	Seq      string    `json:"seq"`
	Tag      string    `json:"tag"`
	KeyID    string    `json:"key_id"`
	SavedAt  string    `json:"saved_at"`
}

// Status is the result class of a verification.
type Status string

const (
	Verified   Status = "verified"
	Mismatch   Status = "mismatch"
	Incomplete Status = "incomplete"
)

// ExitCode maps a status to the documented process exit code.
func (s Status) ExitCode() int {
	switch s {
	case Verified:
		return 0
	case Mismatch:
		return 1
	default:
		return 2
	}
}

// Report explains a verification.
type Report struct {
	Status Status `json:"status"`
	Detail string `json:"detail"`
	// BadSeq is the first sequence that failed, or zero.
	BadSeq int64 `json:"bad_seq,omitzero"`
	// AnchoredThrough is the saved head's sequence once confirmed.
	AnchoredThrough int64 `json:"anchored_through"`
	// Unanchored counts valid events after the saved head.
	Unanchored int64 `json:"unanchored"`
	// Last is the final valid position. It can become the next saved head.
	Last *SavedHead `json:"last,omitempty"`
}

// Record is one ledger row as stored.
type Record = ports.LedgerRecord

// WriteLine writes one export line: the canonical event including its tag. A
// record that Aegis could not have written becomes a line that every verifier
// rejects. An error would make tampering look like an outage.
func WriteLine(w io.Writer, r Record) error {
	line, err := exportLine(r)
	if err != nil {
		stored := r.Payload[:min(len(r.Payload), 1024)]
		if line, err = json.Marshal(map[string]string{"stored": strings.ToValidUTF8(string(stored), "?"), "tag": hex.EncodeToString(r.Tag)}, json.Deterministic(true)); err != nil {
			return err
		}
	}
	_, err = w.Write(append(line, '\n'))
	return err
}

func exportLine(r Record) ([]byte, error) {
	if len(r.Payload) > model.MaxEvent {
		return nil, errors.New("the event is too large")
	}
	value := jsontext.Value(bytes.Clone(r.Payload))
	if err := value.Canonicalize(); err != nil {
		return nil, err
	}
	if value.Kind() != '{' || len(value) == len("{}") {
		return nil, errors.New("the event is not an object")
	}
	// A payload that has a tag of its own fails here as a repeated name.
	out := jsontext.Value(append(value[:len(value)-1:len(value)-1], `,"tag":"`+hex.EncodeToString(r.Tag)+`"}`...))
	return out, out.Canonicalize()
}

// ManifestFor describes a range of records.
func ManifestFor(tenant uuid.UUID, first, last int64, previous []byte, at time.Time) Manifest {
	return Manifest{Format: ExportFormat, TenantID: tenant, FirstSeq: strconv.FormatInt(first, 10),
		LastSeq: strconv.FormatInt(last, 10), PreviousTag: hex.EncodeToString(orGenesis(previous)), ExportedAt: at.UTC().Format(model.TimeFormat)}
}

func orGenesis(tag []byte) []byte {
	if tag == nil {
		return GenesisTag()
	}
	return tag
}

// Trusted is the operator-supplied set of verification keys, by key ID.
type Trusted map[string]ed25519.PublicKey

// NewTrusted indexes public keys by their derived ID.
func NewTrusted(keys ...[]byte) (Trusted, error) {
	out := Trusted{}
	for _, k := range keys {
		if len(k) != ed25519.PublicKeySize {
			return nil, errors.New("audit public key must be 32 bytes")
		}
		out[KeyID(k)] = ed25519.PublicKey(bytes.Clone(k))
	}
	return out, nil
}

// Retired is a public key that was replaced. Through is the event that handed
// the ledger over, the last one that the key signed.
type Retired struct {
	Key     []byte
	Through int64
}

// Keyring knows which key was in use at each event. Someone who can write to
// the database and holds a retired key could otherwise add a later event that
// looks authentic by itself.
type Keyring struct {
	Trusted
	current string
	retired []keyPeriod // in the order of use
}

type keyPeriod struct {
	id      string
	through int64
}

// NewKeyring returns the keys of one installation.
func NewKeyring(current []byte, retired ...Retired) (Keyring, error) {
	keys, periods := [][]byte{current}, []keyPeriod{}
	for _, r := range retired {
		keys, periods = append(keys, r.Key), append(periods, keyPeriod{KeyID(r.Key), r.Through})
	}
	trusted, err := NewTrusted(keys...)
	if err != nil {
		return Keyring{}, err
	}
	slices.SortFunc(periods, func(a, b keyPeriod) int { return cmp.Compare(a.through, b.through) })
	for i, p := range periods {
		switch {
		case p.id == KeyID(current):
			return Keyring{}, errors.New("a retired audit key is the key in use")
		case p.through < 1, i > 0 && p.through == periods[i-1].through:
			return Keyring{}, errors.New("each retired audit key needs its own last event")
		}
	}
	if len(trusted) != len(keys) {
		return Keyring{}, errors.New("a retired audit key is listed twice")
	}
	return Keyring{Trusted: trusted, current: KeyID(current), retired: periods}, nil
}

// At returns the ID of the key that signs the event with this number.
func (k Keyring) At(seq int64) string {
	for _, p := range k.retired {
		if seq <= p.through {
			return p.id
		}
	}
	return k.current
}

// Authenticity is what one stored event proves by itself.
type Authenticity int

const (
	// Forged means that the event is not what was signed.
	Forged Authenticity = iota
	// Foreign means that another key signed the event.
	Foreign
	Authentic
)

// Check verifies one stored event with the key that was in use at its place in
// the ledger. It says nothing about missing events.
func Check(r Record, seq int64, keys Keyring) Authenticity {
	line, err := exportLine(r)
	if err != nil {
		return Forged
	}
	canonical, p, tag, err := parseLine(line)
	if err != nil {
		return Forged
	}
	return keys.check(canonical, p, tag, seq)
}

func (k Keyring) check(canonical []byte, p payload, tag []byte, seq int64) Authenticity {
	key, known := k.Trusted[p.KeyID]
	switch {
	case !known:
		return Foreign
	case p.KeyID != k.At(seq), p.Seq != strconv.FormatInt(seq, 10), !ed25519.Verify(key, message(canonical), tag):
		return Forged
	}
	return Authentic
}

// HandedOver reports whether this event is the one with which the current key of
// the ring gave the ledger to the next one.
func HandedOver(r Record, seq int64, keys Keyring, next string) bool {
	if Check(r, seq, keys) != Authentic {
		return false
	}
	var p payload
	if json.Unmarshal(r.Payload, &p) != nil || p.KeyID != keys.current || p.Kind != model.KindAuditKeyRotated {
		return false
	}
	named, _ := p.SafeSummary["new_key_id"].(string)
	return named == next
}

// Find returns one event of an export if its signature is valid. The rest of
// the export is not checked.
func Find(r io.Reader, keys Keyring, tenant uuid.UUID, seq int64) (Record, error) {
	s, failed := open(r)
	if failed != nil {
		return Record{}, errors.New(failed.Detail)
	}
	if s.tenant != tenant {
		return Record{}, errors.New("the export belongs to another tenant")
	}
	want := strconv.FormatInt(seq, 10)
	for s.in.Scan() {
		canonical, p, tag, err := parseLine(s.in.Bytes())
		if err != nil || p.Seq != want {
			continue
		}
		if p.TenantID != tenant || keys.check(canonical, p, tag, seq) != Authentic {
			return Record{}, fmt.Errorf("event %d in the export has no valid signature", seq)
		}
		return Record{Payload: canonical, Tag: tag}, nil
	}
	return Record{}, fmt.Errorf("the export does not hold event %d", seq)
}

// Same reports whether both records are the same signed event.
func Same(a, b Record) bool {
	first, err := exportLine(a)
	if err != nil {
		return false
	}
	second, err := exportLine(b)
	return err == nil && bytes.Equal(first, second)
}

// Follows reports whether the second event names the first as the one before.
func Follows(first, second Record) bool {
	var p struct {
		PrevTag string `json:"prev_tag"`
	}
	return json.Unmarshal(second.Payload, &p) == nil && p.PrevTag == hex.EncodeToString(first.Tag)
}

// maxLine bounds one exported event.
const maxLine = model.MaxEvent + 1024

// span is an opened export.
type span struct {
	in          *bufio.Scanner
	tenant      uuid.UUID
	first, last int64
	previous    []byte
}

func open(r io.Reader) (span, *Report) {
	s := span{in: bufio.NewScanner(r)}
	s.in.Buffer(make([]byte, 64<<10), maxLine)
	if !s.in.Scan() {
		return s, &Report{Status: Incomplete, Detail: "the export is empty"}
	}
	var m Manifest
	if err := json.Unmarshal(s.in.Bytes(), &m, json.RejectUnknownMembers(true)); err != nil || m.Format != ExportFormat {
		return s, &Report{Status: Incomplete, Detail: "the export has no valid manifest"}
	}
	var errFirst, errLast, errPrev error
	s.tenant = m.TenantID
	s.first, errFirst = parseSeq(m.FirstSeq)
	s.last, errLast = parseSeq(m.LastSeq)
	s.previous, errPrev = hex.DecodeString(m.PreviousTag)
	if errFirst != nil || errLast != nil || errPrev != nil || len(s.previous) != TagSize || s.first < 1 {
		return s, &Report{Status: Mismatch, Detail: "the manifest is not valid"}
	}
	if s.last < s.first-1 {
		return s, &Report{Status: Mismatch, BadSeq: s.last + 1, Detail: fmt.Sprintf("the ledger ends at %d, before the requested range", s.last)}
	}
	return s, nil
}

// Walker verifies one ledger in consecutive ranges. It keeps the end of the
// last range apart from the saved head, so events before the saved head can be
// checked again.
type Walker struct {
	trusted  Trusted
	head     *SavedHead
	at       *SavedHead
	anchored bool
	frozen   bool
	changed  bool
	// restored accepts that another event took the place of the saved head.
	restored bool
	// ring limits each key to its place, if the caller knows it.
	ring      *Keyring
	keys      []string
	recovered *Recovery
	// start is the event before a ledger that does not start at the first one.
	// It counts only if a signed event says that the owner removed the rest.
	start     *SavedHead
	explained bool
}

// Recovery is an event that records a restore from a backup.
type Recovery struct {
	// Tag is the signature of the event.
	Tag string
	seq string
	tag string
	// keys are the audit keys that were in use until then.
	keys []string
}

// Replaces reports whether the restore was made for a verifier that had
// confirmed exactly this position. An audit key that was replaced before that
// position cannot vouch for a restore.
func (r *Recovery) Replaces(head *SavedHead) bool {
	return r.seq == head.Seq && r.tag == head.Tag && slices.Contains(r.keys, head.KeyID)
}

// Walk starts at the first event.
func Walk(trusted Trusted, head *SavedHead) *Walker { return &Walker{trusted: trusted, head: head} }

// WalkRestored starts at the first event of a ledger that may come from a
// backup. A ledger without the saved head stays incomplete and is no mismatch,
// because the caller decides with Recovered.
func WalkRestored(trusted Trusted, head *SavedHead) *Walker {
	return &Walker{trusted: trusted, head: head, restored: true}
}

// Again starts over with the first event.
func (w *Walker) Again() *Walker { return Walk(w.trusted, w.head) }

// Under also requires that each key signed only the events that the ring gives
// it. Without a ring the walk believes each signed rotation.
func (w *Walker) Under(ring Keyring) *Walker {
	w.ring = &ring
	return w
}

// Recovered is the newest recovery in the ranges read so far, or nil.
func (w *Walker) Recovered() *Recovery { return w.recovered }

// Resume starts right after the saved head and trusts everything before it.
func Resume(trusted Trusted, head *SavedHead) *Walker {
	return &Walker{trusted: trusted, head: head, at: head, anchored: true}
}

// Freeze reports whether the newest freeze of dispatch in the ranges read so
// far is still open, and whether they contain a change of it at all.
func (w *Walker) Freeze() (open, seen bool) { return w.frozen, w.changed }

// Whole reports whether nothing is missing before the ranges read so far. That
// is so if they start at the first event, or if one of their signed events says
// that the owner removed exactly the events before them.
func (w *Walker) Whole() bool { return w.start == nil || w.explained }

// Unexplained says what is wrong if a ledger ends and is not whole.
func (w *Walker) Unexplained() Report {
	seq, _ := parseSeq(w.start.Seq)
	return Report{Status: Mismatch, BadSeq: seq, Detail: "the ledger starts after event " + w.start.Seq + ", and no signed event says that the events before it were removed"}
}

// At is the last valid position, or nil at the start.
func (w *Walker) At() *SavedHead { return w.at }

// Next verifies the range that follows. The result stays incomplete until the
// saved head was found. An empty range is the end of the ledger.
func (w *Walker) Next(r io.Reader) Report {
	if len(w.trusted) == 0 {
		return Report{Status: Incomplete, Detail: "no public key was supplied"}
	}
	s, failed := open(r)
	if failed != nil {
		return *failed
	}
	return w.check(s)
}

// Verify checks an export offline. It never consults a database. A nil head or
// an empty key set yields Incomplete, never Verified.
//
// Several exports must continue each other. An archive of removed events and an
// export of the rest are checked as one ledger that way.
func Verify(trusted Trusted, head *SavedHead, exports ...io.Reader) (report Report) {
	if len(trusted) == 0 || len(exports) == 0 {
		return Report{Status: Incomplete, Detail: "no public key or no export was supplied"}
	}
	w := Walk(trusted, head)
	for i, r := range exports {
		s, failed := open(r)
		if failed != nil {
			return *failed
		}
		if i == 0 && s.first > 1 && head != nil && head.Seq == strconv.FormatInt(s.first-1, 10) {
			w = Resume(trusted, head)
		}
		if report = w.check(s); report.Status == Mismatch || report.Last == nil {
			return report
		}
	}
	switch {
	case !w.Whole():
		return Report{Status: Incomplete, Detail: "the export does not start at the first event or right after the saved head, and it does not say that the events before it were removed"}
	case report.Status == Incomplete && head != nil && report.Last != nil:
		return missing(head, report.Last)
	}
	return report
}

// Sealed checks an archive of the events after one position and returns its
// last event. The tag of the position is nil before the first event.
func Sealed(r io.Reader, keys Keyring, tenant uuid.UUID, after int64, tag []byte) (last SavedHead, used []string, err error) {
	s, failed := open(r)
	if failed != nil {
		return last, nil, errors.New(failed.Detail)
	}
	if s.tenant != tenant || s.first != after+1 || s.last < s.first || !bytes.Equal(s.previous, orGenesis(tag)) {
		return last, nil, fmt.Errorf("the archive does not start with event %d of this ledger", after+1)
	}
	w := Walk(keys.Trusted, nil).Under(keys)
	if after > 0 {
		w.at = position(tenant, after, tag, keys.At(after+1))
	}
	report := w.check(s)
	if report.Status == Mismatch || report.Last == nil {
		return last, nil, fmt.Errorf("the archive is not valid at event %d: %s", report.BadSeq, report.Detail)
	}
	return *report.Last, w.keys, nil
}

func before(seq int64, start *SavedHead) bool {
	first, err := parseSeq(start.Seq)
	return err == nil && seq < first
}

func missing(head, last *SavedHead) Report {
	seq, _ := parseSeq(last.Seq)
	return Report{Status: Mismatch, BadSeq: seq + 1, Detail: "events through the saved head " + head.Seq + " are missing"}
}

func (w *Walker) check(s span) Report {
	var headSeq int64
	var headTag []byte
	if w.head != nil {
		var errSeq, errTag error
		headSeq, errSeq = parseSeq(w.head.Seq)
		headTag, errTag = hex.DecodeString(w.head.Tag)
		if errSeq != nil || errTag != nil || len(headTag) != TagSize || w.head.Format != HeadFormat {
			return Report{Status: Incomplete, Detail: "the saved head is not valid"}
		}
		if w.head.TenantID != s.tenant {
			return Report{Status: Mismatch, Detail: "the saved head belongs to another tenant"}
		}
	}

	// The first event needs a trusted starting point.
	currentKey := ""
	switch {
	case w.at == nil && s.first == 1:
		if !bytes.Equal(s.previous, GenesisTag()) {
			return Report{Status: Mismatch, BadSeq: 1, Detail: "the first event does not start the chain"}
		}
	case w.at == nil:
		// Only a later event can say that the owner removed what is missing.
		w.start = position(s.tenant, s.first-1, s.previous, "")
		if w.head != nil && headSeq == s.first-1 {
			if w.anchored = bytes.Equal(s.previous, headTag); !w.anchored && !w.restored {
				return Report{Status: Mismatch, BadSeq: headSeq, Detail: "the ledger does not start after the saved head"}
			}
		}
		if w.head != nil && headSeq < s.first {
			// The chain does not lead back to the saved head, so only its key can
			// vouch for the rest. Another trusted key may be a retired one. An old
			// copy of the head from before a change of the key is refused as well.
			currentKey = w.head.KeyID
		}
	default:
		if w.at.Seq != strconv.FormatInt(s.first-1, 10) || w.at.Tag != hex.EncodeToString(s.previous) {
			return Report{Status: Mismatch, BadSeq: s.first, Detail: "the range does not continue from the saved head"}
		}
		currentKey = w.at.KeyID
	}
	if currentKey != "" && !slices.Contains(w.keys, currentKey) {
		w.keys = append(w.keys, currentKey)
	}

	seq, prev := s.first-1, s.previous
	for s.in.Scan() {
		seq++
		bad := func(detail string) Report {
			return Report{Status: Mismatch, BadSeq: seq, Detail: detail}
		}
		canonical, p, tag, err := parseLine(s.in.Bytes())
		if err != nil {
			return bad("the event is not a valid canonical record")
		}
		switch {
		case p.Schema != model.EventSchema:
			return bad("the event schema is not supported")
		case p.TenantID != s.tenant:
			return bad("the event belongs to another tenant")
		case p.Seq != strconv.FormatInt(seq, 10):
			return bad("the sequence is broken")
		case p.PrevTag != hex.EncodeToString(prev):
			return bad("the event does not continue the previous one")
		}
		if currentKey == "" {
			currentKey = p.KeyID
			if _, ok := w.trusted[currentKey]; !ok {
				return bad("the event names a key that is not trusted")
			}
			w.keys = append(w.keys, currentKey)
		}
		if p.KeyID != currentKey {
			return bad("the event names an unannounced key")
		}
		if w.ring != nil && w.ring.At(seq) != currentKey {
			return bad("the event names a key that was not in use at this place")
		}
		key, ok := w.trusted[currentKey]
		if !ok {
			return Report{Status: Incomplete, BadSeq: seq, Detail: "a rotation announced key " + currentKey + ", whose public key was not supplied"}
		}
		if !ed25519.Verify(key, message(canonical), tag) {
			return bad("the signature is not valid")
		}
		switch p.Kind {
		case model.KindDispatchFrozen:
			w.frozen, w.changed = true, true
		case model.KindDispatchUnfrozen:
			w.frozen, w.changed = false, true
		case model.KindLedgerTrimmed:
			through, _ := p.SafeSummary[model.SummaryRemovedSeq].(string)
			had, _ := p.SafeSummary[model.SummaryRemovedTag].(string)
			w.explained = w.explained || w.start != nil && through == w.start.Seq && had == w.start.Tag
		case model.KindLedgerRecovered:
			// Without a saved position the event names none.
			at, _ := p.SafeSummary[model.SummaryConfirmedSeq].(string)
			had, _ := p.SafeSummary[model.SummaryConfirmedTag].(string)
			w.recovered = &Recovery{Tag: hex.EncodeToString(tag), seq: at, tag: had, keys: slices.Clone(w.keys)}
		}
		if p.Kind == model.KindAuditKeyRotated {
			next, _ := p.SafeSummary["new_key_id"].(string)
			if len(next) != 16 {
				return bad("the key rotation names no key")
			}
			currentKey = next
			w.keys = append(w.keys, next)
		}
		if w.head != nil && seq == headSeq {
			w.anchored = bytes.Equal(tag, headTag)
			if !w.anchored && !w.restored {
				return bad("the event differs from the saved head")
			}
		}
		prev = tag
	}
	if err := s.in.Err(); errors.Is(err, bufio.ErrTooLong) {
		return Report{Status: Mismatch, BadSeq: seq + 1, Detail: "the event is larger than Aegis writes"}
	} else if err != nil {
		return Report{Status: Incomplete, BadSeq: seq + 1, Detail: "the export could not be read completely"}
	}
	if seq != s.last {
		return Report{Status: Mismatch, BadSeq: seq + 1, Detail: fmt.Sprintf("the manifest promises events through %d", s.last)}
	}
	w.at = position(s.tenant, seq, prev, currentKey)
	switch {
	case !w.Whole() && seq == s.first-1:
		return w.Unexplained()
	case !w.Whole():
		return Report{Status: Incomplete, Detail: "no event so far says that the events before the start were removed", Last: w.at}
	case w.head == nil:
		return Report{Status: Incomplete, Detail: "the chain is internally valid, but no saved head was supplied", Unanchored: seq, Last: w.at}
	case !w.anchored && w.start != nil && before(headSeq, w.start):
		return Report{Status: Incomplete, Detail: "the owner removed the events through " + w.start.Seq + ", and the saved head " + w.head.Seq + " is one of them: use the newest copy of it"}
	case !w.anchored && seq == s.first-1:
		return missing(w.head, w.at)
	case !w.anchored:
		return Report{Status: Incomplete, Detail: "the saved head was not reached yet", Last: w.at}
	}
	return Report{Status: Verified, Detail: "the chain is valid and contains the saved head", AnchoredThrough: headSeq, Unanchored: seq - headSeq, Last: w.at}
}

func position(tenant uuid.UUID, seq int64, tag []byte, keyID string) *SavedHead {
	return &SavedHead{Format: HeadFormat, TenantID: tenant, Seq: strconv.FormatInt(seq, 10), Tag: hex.EncodeToString(tag), KeyID: keyID}
}

func parseSeq(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != s {
		return 0, errors.New("invalid sequence")
	}
	return n, nil
}

// parseLine splits an exported line into its signed bytes, fields and tag.
func parseLine(line []byte) (canonical []byte, p payload, tag []byte, err error) {
	var fields map[string]jsontext.Value
	if err = json.Unmarshal(line, &fields); err != nil {
		return nil, p, nil, err
	}
	var tagHex string
	if err = json.Unmarshal(fields["tag"], &tagHex); err != nil {
		return nil, p, nil, err
	}
	if tag, err = hex.DecodeString(tagHex); err != nil || len(tag) != TagSize {
		return nil, p, nil, errors.New("invalid tag")
	}
	delete(fields, "tag")
	raw, err := json.Marshal(fields, json.Deterministic(true))
	if err != nil {
		return nil, p, nil, err
	}
	value := jsontext.Value(raw)
	if err = value.Canonicalize(); err != nil {
		return nil, p, nil, err
	}
	if err = json.Unmarshal(value, &p, json.RejectUnknownMembers(true)); err != nil {
		return nil, p, nil, err
	}
	return value, p, tag, nil
}
