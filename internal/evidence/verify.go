package evidence

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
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

// WriteLine writes one export line: the canonical event including its tag.
func WriteLine(w io.Writer, r Record) error {
	value := jsontext.Value(bytes.Clone(r.Payload))
	if err := value.Canonicalize(); err != nil {
		return err
	}
	// The payload is a non-empty object, so the tag can be appended and the
	// whole object canonicalized again.
	line := append(value[:len(value)-1:len(value)-1], `,"tag":"`+hex.EncodeToString(r.Tag)+`"}`...)
	out := jsontext.Value(line)
	if err := out.Canonicalize(); err != nil {
		return err
	}
	_, err := w.Write(append(out, '\n'))
	return err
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

// maxLine bounds one exported event.
const maxLine = 1 << 20

// Verify checks an export offline. It never consults a database. A nil head or
// an empty key set yields Incomplete, never Verified.
func Verify(r io.Reader, trusted Trusted, head *SavedHead) Report {
	if len(trusted) == 0 {
		return Report{Status: Incomplete, Detail: "no public key was supplied"}
	}
	in := bufio.NewScanner(r)
	in.Buffer(make([]byte, 64<<10), maxLine)
	if !in.Scan() {
		return Report{Status: Incomplete, Detail: "the export is empty"}
	}
	var m Manifest
	if err := json.Unmarshal(in.Bytes(), &m, json.RejectUnknownMembers(true)); err != nil || m.Format != ExportFormat {
		return Report{Status: Incomplete, Detail: "the export has no valid manifest"}
	}
	first, errFirst := parseSeq(m.FirstSeq)
	last, errLast := parseSeq(m.LastSeq)
	prev, errPrev := hex.DecodeString(m.PreviousTag)
	if errFirst != nil || errLast != nil || errPrev != nil || len(prev) != TagSize || first < 1 {
		return Report{Status: Mismatch, Detail: "the manifest is not valid"}
	}
	if last < first-1 {
		return Report{Status: Mismatch, BadSeq: last + 1, Detail: fmt.Sprintf("the ledger ends at %d, before the requested range", last)}
	}

	var headSeq int64
	var headTag []byte
	if head != nil {
		var err error
		if headSeq, err = parseSeq(head.Seq); err != nil || head.Format != HeadFormat {
			return Report{Status: Incomplete, Detail: "the saved head is not valid"}
		}
		if headTag, err = hex.DecodeString(head.Tag); err != nil || len(headTag) != TagSize {
			return Report{Status: Incomplete, Detail: "the saved head is not valid"}
		}
		if head.TenantID != m.TenantID {
			return Report{Status: Mismatch, Detail: "the saved head belongs to another tenant"}
		}
	}

	// The first event needs a trusted starting point.
	currentKey := ""
	switch {
	case first == 1:
		if !bytes.Equal(prev, GenesisTag()) {
			return Report{Status: Mismatch, BadSeq: 1, Detail: "the first event does not start the chain"}
		}
	case head != nil && headSeq == first-1:
		if !bytes.Equal(prev, headTag) {
			return Report{Status: Mismatch, BadSeq: first, Detail: "the range does not continue from the saved head"}
		}
		currentKey = head.KeyID
	default:
		return Report{Status: Incomplete, Detail: "the export does not start at the first event or right after the saved head"}
	}

	anchored := head != nil && headSeq == first-1 && first > 1
	seq := first - 1
	for in.Scan() {
		seq++
		bad := func(detail string) Report {
			return Report{Status: Mismatch, BadSeq: seq, Detail: detail}
		}
		canonical, p, tag, err := parseLine(in.Bytes())
		if err != nil {
			return bad("the event is not a valid canonical record")
		}
		switch {
		case p.Schema != model.EventSchema:
			return bad("the event schema is not supported")
		case p.TenantID != m.TenantID:
			return bad("the event belongs to another tenant")
		case p.Seq != strconv.FormatInt(seq, 10):
			return bad("the sequence is broken")
		case p.PrevTag != hex.EncodeToString(prev):
			return bad("the event does not continue the previous one")
		}
		if currentKey == "" {
			currentKey = p.KeyID
			if _, ok := trusted[currentKey]; !ok {
				return bad("the event names a key that is not trusted")
			}
		}
		if p.KeyID != currentKey {
			return bad("the event names an unannounced key")
		}
		key, ok := trusted[currentKey]
		if !ok {
			return Report{Status: Incomplete, BadSeq: seq, Detail: "a rotation announced key " + currentKey + ", whose public key was not supplied"}
		}
		if !ed25519.Verify(key, message(canonical), tag) {
			return bad("the signature is not valid")
		}
		if p.Kind == model.KindAuditKeyRotated {
			next, _ := p.SafeSummary["new_key_id"].(string)
			if len(next) != 16 {
				return bad("the key rotation names no key")
			}
			currentKey = next
		}
		if head != nil && seq == headSeq {
			if !bytes.Equal(tag, headTag) {
				return bad("the event differs from the saved head")
			}
			anchored = true
		}
		prev = tag
	}
	if err := in.Err(); err != nil {
		return Report{Status: Incomplete, BadSeq: seq + 1, Detail: "the export could not be read completely"}
	}
	if seq != last {
		return Report{Status: Mismatch, BadSeq: seq + 1, Detail: fmt.Sprintf("the manifest promises events through %d", last)}
	}
	if head == nil {
		return Report{Status: Incomplete, Detail: "the chain is internally valid, but no saved head was supplied",
			Unanchored: seq - first + 1, Last: position(m.TenantID, seq, prev, currentKey)}
	}
	if !anchored {
		return Report{Status: Mismatch, BadSeq: seq + 1, Detail: fmt.Sprintf("events through the saved head %d are missing", headSeq)}
	}
	return Report{Status: Verified, Detail: "the chain is valid and contains the saved head",
		AnchoredThrough: headSeq, Unanchored: seq - headSeq, Last: position(m.TenantID, seq, prev, currentKey)}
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
