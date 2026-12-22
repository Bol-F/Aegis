// Package identity turns credentials into verified principals. Nothing in a
// request body or label can influence the result.
package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"regexp"
	"strings"
)

// Token prefixes keep agent and human credentials apart.
const (
	AgentPrefix  = "aegis_agt_"
	ReaderPrefix = "aegis_rdr_"
)

const (
	keyIDLen  = 16
	secretLen = 64
)

var tokenBody = regexp.MustCompile(`^[0-9a-f]{16}_[0-9a-f]{64}$`)

// Issued is a new opaque credential. Raw is shown once and never stored.
type Issued struct {
	Raw    string
	KeyID  string
	Digest []byte
}

// NewToken creates a credential from 32 random bytes and a random key ID.
func NewToken(prefix string) Issued {
	var id [keyIDLen / 2]byte
	var secret [secretLen / 2]byte
	_, _ = rand.Read(id[:]) // crypto/rand.Read never returns an error.
	_, _ = rand.Read(secret[:])
	raw := prefix + hex.EncodeToString(id[:]) + "_" + hex.EncodeToString(secret[:])
	return Issued{Raw: raw, KeyID: hex.EncodeToString(id[:]), Digest: digest(raw)}
}

// ParseToken returns the key ID and digest of a well-formed token.
func ParseToken(prefix, raw string) (Issued, bool) {
	body, ok := strings.CutPrefix(raw, prefix)
	if !ok || !tokenBody.MatchString(body) {
		return Issued{}, false
	}
	return Issued{Raw: raw, KeyID: body[:keyIDLen], Digest: digest(raw)}, true
}

func digest(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

func sameDigest(a, b []byte) bool {
	return len(a) == sha256.Size && subtle.ConstantTimeCompare(a, b) == 1
}
