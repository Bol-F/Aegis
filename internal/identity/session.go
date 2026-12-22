package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Session limits.
const (
	SessionIdle     = 15 * time.Minute
	SessionLifetime = 8 * time.Hour
)

// Appender records evidence inside a transaction.
type Appender interface {
	Append(ctx context.Context, tx ports.LedgerTx, e model.Event) error
}

// Sessions manages server-side browser sessions.
type Sessions struct {
	store  ports.SessionStore
	ledger Appender
}

// NewSessions returns a session manager.
func NewSessions(store ports.SessionStore, ledger Appender) *Sessions {
	return &Sessions{store: store, ledger: ledger}
}

// Principal is a signed-in person. Roles are read afresh for every request.
type Principal struct {
	Person    ports.Person
	SessionID uuid.UUID
	ExpiresAt time.Time
	// CSRF is derived from the session cookie and is safe to give to its owner.
	CSRF string
}

// Has reports whether the person holds any of the roles.
func (p Principal) Has(roles ...string) bool {
	for _, have := range p.Person.Roles {
		for _, want := range roles {
			if have == want {
				return true
			}
		}
	}
	return false
}

// SignInWithReaderToken exchanges the local demo token for a session.
func (s *Sessions) SignInWithReaderToken(ctx context.Context, request uuid.UUID, raw string) (cookie string, p Principal, err error) {
	token, ok := ParseToken(ReaderPrefix, raw)
	if !ok {
		return "", p, ErrUnauthenticated
	}
	c, err := s.store.ReaderCredential(ctx, token.KeyID)
	if errors.Is(err, ports.ErrNotFound) {
		return "", p, ErrUnauthenticated
	}
	if err != nil {
		return "", p, err
	}
	if !sameDigest(c.Digest, token.Digest) || !c.Usable {
		return "", p, ErrUnauthenticated
	}
	return s.Open(ctx, request, c.PersonID, &c.ID)
}

// Open starts a session for a verified person who has at least one role.
func (s *Sessions) Open(ctx context.Context, request, person uuid.UUID, credential *uuid.UUID) (cookie string, p Principal, err error) {
	who, err := s.store.Person(ctx, person)
	if errors.Is(err, ports.ErrNotFound) || (err == nil && (!who.Active || len(who.Roles) == 0)) {
		return "", p, ErrUnauthenticated
	}
	if err != nil {
		return "", p, err
	}
	var secret [32]byte
	_, _ = rand.Read(secret[:]) // crypto/rand.Read never returns an error.
	cookie = base64.RawURLEncoding.EncodeToString(secret[:])
	p = Principal{Person: who, SessionID: uuid.New(), CSRF: csrf(cookie)}
	err = s.store.InSessionTx(ctx, func(ctx context.Context, tx ports.SessionTx) error {
		var err error
		if p.ExpiresAt, err = tx.InsertSession(ctx, p.SessionID, person, credential, digest(cookie), SessionLifetime); err != nil {
			return err
		}
		return s.ledger.Append(ctx, tx, sessionEvent(model.KindSessionOpened, request, person, credential))
	})
	if err != nil {
		return "", Principal{}, err
	}
	return cookie, p, nil
}

// Authenticate resolves a session cookie and rechecks membership.
func (s *Sessions) Authenticate(ctx context.Context, cookie string) (Principal, error) {
	if len(cookie) != base64.RawURLEncoding.EncodedLen(32) {
		return Principal{}, ErrUnauthenticated
	}
	session, err := s.store.LiveSession(ctx, digest(cookie), SessionIdle)
	if errors.Is(err, ports.ErrNotFound) {
		return Principal{}, ErrUnauthenticated
	}
	if err != nil {
		return Principal{}, err
	}
	who, err := s.store.Person(ctx, session.PersonID)
	if errors.Is(err, ports.ErrNotFound) || (err == nil && (!who.Active || len(who.Roles) == 0)) {
		return Principal{}, ErrUnauthenticated
	}
	if err != nil {
		return Principal{}, err
	}
	return Principal{Person: who, SessionID: session.ID, ExpiresAt: session.ExpiresAt, CSRF: csrf(cookie)}, nil
}

// Close revokes the current session.
func (s *Sessions) Close(ctx context.Context, request uuid.UUID, p Principal) error {
	return s.store.InSessionTx(ctx, func(ctx context.Context, tx ports.SessionTx) error {
		revoked, err := tx.RevokeSession(ctx, p.SessionID)
		if err != nil || !revoked {
			return err
		}
		return s.ledger.Append(ctx, tx, sessionEvent(model.KindSessionClosed, request, p.Person.ID, nil))
	})
}

func sessionEvent(kind string, request, person uuid.UUID, credential *uuid.UUID) model.Event {
	return model.Event{RequestID: &request, ActorType: model.ActorPerson, ActorID: model.Ptr(person.String()), CredentialID: credential, Kind: kind}
}

// csrf derives a token that only the holder of the session cookie can know.
func csrf(cookie string) string {
	sum := sha256.Sum256([]byte("aegis.csrf.v1\x00" + cookie))
	return hex.EncodeToString(sum[:])
}
