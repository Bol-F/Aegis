// Package evidence canonicalizes, signs, appends and verifies ledger events.
package evidence

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

// TagSize is the length of an Ed25519 signature.
const TagSize = ed25519.SignatureSize

// GenesisTag precedes the first event.
func GenesisTag() []byte { return make([]byte, TagSize) }

// ErrKeyMismatch means that the mounted signing key is not the key that the
// ledger expects next.
var ErrKeyMismatch = errors.New("audit signing key does not match the ledger")

// KeyID derives a public identifier from key material. For the audit pair it
// must be given the public key.
func KeyID(material []byte) string {
	h := sha256.New()
	h.Write([]byte("aegis.keyid.v1"))
	h.Write([]byte{0})
	h.Write(material)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Signer holds the private audit key. Its zero value cannot sign.
type Signer struct {
	key ed25519.PrivateKey
	id  string
}

// NewSigner builds a signer from a 32-byte Ed25519 seed.
func NewSigner(seed []byte) (*Signer, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("audit signing key must be 32 bytes")
	}
	key := ed25519.NewKeyFromSeed(seed)
	return &Signer{key: key, id: KeyID(key.Public().(ed25519.PublicKey))}, nil
}

// KeyID identifies the key pair.
func (s *Signer) KeyID() string { return s.id }

// Public returns the verification key.
func (s *Signer) Public() ed25519.PublicKey { return s.key.Public().(ed25519.PublicKey) }

// String keeps the key out of logs and error messages.
func (s *Signer) String() string { return "signer(" + s.id + ")" }

// GoString keeps the key out of %#v output.
func (s *Signer) GoString() string { return s.String() }

// payload is the persisted event format aegis.event.v1. Field names and types
// are frozen. A change needs a new schema name and a format transition.
type payload struct {
	Schema              string         `json:"schema"`
	Seq                 string         `json:"seq"`
	EventID             uuid.UUID      `json:"event_id"`
	At                  string         `json:"at"`
	TenantID            uuid.UUID      `json:"tenant_id"`
	RequestID           *uuid.UUID     `json:"request_id"`
	ActorType           string         `json:"actor_type"`
	ActorID             *string        `json:"actor_id"`
	CredentialID        *uuid.UUID     `json:"credential_id"`
	Kind                string         `json:"kind"`
	CallID              *uuid.UUID     `json:"call_id"`
	AgentID             *uuid.UUID     `json:"agent_id"`
	Tool                *string        `json:"tool"`
	IntegrationID       *uuid.UUID     `json:"integration_id"`
	IntegrationRevision *int           `json:"integration_revision"`
	PolicyRevision      *int           `json:"policy_revision"`
	PolicyDigest        *string        `json:"policy_digest"`
	MatchedRules        []string       `json:"matched_rules"`
	Decision            *string        `json:"decision"`
	State               *string        `json:"state"`
	Reason              *string        `json:"reason"`
	SafeSummary         map[string]any `json:"safe_summary"`
	SignalCodes         []string       `json:"signal_codes"`
	ApprovalID          *uuid.UUID     `json:"approval_id"`
	TargetReceiptRef    *string        `json:"target_receipt_ref"`
	KeyID               string         `json:"key_id"`
	PrevTag             string         `json:"prev_tag"`
}

// message is the exact input of the signature.
func message(canonical []byte) []byte {
	out := make([]byte, 0, len(model.EventSchema)+1+len(canonical))
	out = append(out, model.EventSchema...)
	out = append(out, 0)
	return append(out, canonical...)
}

func text[T ~string](v *T) *string {
	if v == nil {
		return nil
	}
	return model.Ptr(string(*v))
}

func build(tenant uuid.UUID, head model.Head, keyID string, e model.Event) ([]byte, error) {
	if err := checkSummary(e.SafeSummary); err != nil {
		return nil, err
	}
	p := payload{
		Schema: model.EventSchema, Seq: strconv.FormatInt(head.Seq+1, 10), EventID: e.EventID,
		At: head.Now.UTC().Truncate(time.Microsecond).Format(model.TimeFormat), TenantID: tenant,
		RequestID: e.RequestID, ActorType: e.ActorType, ActorID: e.ActorID, CredentialID: e.CredentialID,
		Kind: e.Kind, CallID: e.CallID, AgentID: e.AgentID, Tool: e.Tool,
		IntegrationID: e.IntegrationID, IntegrationRevision: e.IntegrationRevision,
		PolicyRevision: e.PolicyRevision, PolicyDigest: e.PolicyDigest, MatchedRules: e.MatchedRules,
		Decision: text(e.Decision), State: text(e.State), Reason: text(e.Reason),
		SafeSummary: e.SafeSummary, SignalCodes: e.SignalCodes, ApprovalID: e.ApprovalID,
		TargetReceiptRef: e.ReceiptRef, KeyID: keyID, PrevTag: hex.EncodeToString(head.Tag),
	}
	return strict.Canonical(p)
}

// checkSummary allows only flat, bounded values. It is the last guard against
// raw input entering the ledger.
func checkSummary(m map[string]any) error {
	if len(m) > 16 {
		return errors.New("event summary has too many fields")
	}
	for name, v := range m {
		switch x := v.(type) {
		case string:
			if len(x) > 256 {
				return fmt.Errorf("event summary field %s is too long", name)
			}
		case bool, int, int32:
		case int64:
			if x > 1<<53 || x < -(1<<53) {
				return fmt.Errorf("event summary field %s is out of range", name)
			}
		default:
			return fmt.Errorf("event summary field %s has type %T", name, v)
		}
	}
	return nil
}

// Writer appends signed events for one tenant.
type Writer struct {
	tenant uuid.UUID
	signer *Signer
}

// NewWriter returns a writer bound to one tenant and one signing key.
func NewWriter(tenant uuid.UUID, signer *Signer) *Writer {
	return &Writer{tenant: tenant, signer: signer}
}

// KeyID identifies the signing key.
func (w *Writer) KeyID() string { return w.signer.id }

// Append locks the head, signs the event and stores it. The caller's
// transaction must also contain the state change that the event describes.
func (w *Writer) Append(ctx context.Context, tx ports.LedgerTx, e model.Event) error {
	head, err := tx.LockHead(ctx)
	if err != nil {
		return err
	}
	if head.KeyID != w.signer.id {
		return ErrKeyMismatch
	}
	if e.EventID == uuid.Nil() {
		e.EventID = uuid.New()
	}
	canonical, err := build(w.tenant, head, w.signer.id, e)
	if err != nil {
		return err
	}
	return tx.AppendEvent(ctx, canonical, ed25519.Sign(w.signer.key, message(canonical)))
}
