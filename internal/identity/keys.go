package identity

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	// maxKeyAge is how long a published key counts after the last look.
	maxKeyAge = 5 * time.Minute
	// earlyRefresh starts a background refresh, so requests rarely wait.
	earlyRefresh = 4 * time.Minute
	// unknownKeyPause limits how often an unknown key ID causes a refresh.
	unknownKeyPause = 30 * time.Second
	// failurePause spaces attempts while the issuer is down.
	failurePause = 5 * time.Second
	maxKeys      = 32
)

// keySet caches the signing keys of one issuer.
type keySet struct {
	client *http.Client
	issuer string
	now    func() time.Time

	mu          sync.Mutex
	keys        []jose.JSONWebKey
	loaded      time.Time
	nextUnknown time.Time
	nextTry     time.Time
	running     *keyFetch
}

type keyFetch struct {
	done chan struct{}
	err  error
}

// find returns the public key for a key ID. It waits for at most one refresh
// and only as long as ctx allows.
func (k *keySet) find(ctx context.Context, id, algorithm string) (any, error) {
	for waited := false; ; waited = true {
		k.mu.Lock()
		now := k.now()
		age := now.Sub(k.loaded)
		fresh := !k.loaded.IsZero() && age >= 0 && age < maxKeyAge
		if fresh {
			for _, key := range k.keys {
				if key.KeyID == id && (key.Algorithm == "" || key.Algorithm == algorithm) {
					if age >= earlyRefresh {
						k.refresh(now)
					}
					k.mu.Unlock()
					return key.Key, nil
				}
			}
			if waited || (k.running == nil && now.Before(k.nextUnknown)) {
				k.mu.Unlock()
				return nil, ErrUnauthenticated
			}
			k.nextUnknown = now.Add(unknownKeyPause)
		}
		fetch := k.refresh(now)
		k.mu.Unlock()
		if fetch == nil {
			return nil, ErrUnverifiable
		}
		select {
		case <-fetch.done:
			if fetch.err != nil {
				return nil, ErrUnverifiable
			}
		case <-ctx.Done():
			return nil, ErrUnverifiable
		}
	}
}

// refresh joins or starts a fetch. It returns nil shortly after a failure. The
// caller holds the lock.
func (k *keySet) refresh(now time.Time) *keyFetch {
	if k.running != nil {
		return k.running
	}
	if now.Before(k.nextTry) {
		return nil
	}
	f := &keyFetch{done: make(chan struct{})}
	k.running = f
	// The fetch outlives a request with a short deadline, so the next one
	// finds the keys.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), providerTimeout)
		defer cancel()
		keys, err := k.fetch(ctx)
		k.mu.Lock()
		defer k.mu.Unlock()
		if err == nil {
			k.keys, k.loaded = keys, k.now()
		} else {
			f.err, k.nextTry = err, k.now().Add(failurePause)
		}
		k.running = nil
		close(f.done)
	}()
	return f
}

func (k *keySet) get(ctx context.Context, address string) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Accept", "application/json")
	res, err := k.client.Do(r)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("the issuer did not answer with a document")
	}
	return io.ReadAll(res.Body)
}

// keyAddress reads the issuer metadata, first in the OAuth form and then in
// the OpenID Connect form.
func (k *keySet) keyAddress(ctx context.Context) (string, error) {
	u, err := url.Parse(k.issuer)
	if err != nil {
		return "", err
	}
	path := strings.TrimSuffix(u.Path, "/")
	failed := errors.New("no issuer metadata")
	for _, candidate := range []string{"/.well-known/oauth-authorization-server" + path, path + "/.well-known/openid-configuration"} {
		at := *u
		at.Path = candidate
		body, err := k.get(ctx, at.String())
		if err != nil {
			failed = err
			continue
		}
		var meta struct {
			Issuer string `json:"issuer"`
			Keys   string `json:"jwks_uri"`
		}
		if err := json.Unmarshal(body, &meta); err != nil || meta.Issuer != k.issuer || !sameScheme(k.issuer, meta.Keys) {
			failed = errors.New("the issuer metadata does not match the configuration")
			continue
		}
		return meta.Keys, nil
	}
	return "", failed
}

func (k *keySet) fetch(ctx context.Context) ([]jose.JSONWebKey, error) {
	address, err := k.keyAddress(ctx)
	if err != nil {
		return nil, err
	}
	body, err := k.get(ctx, address)
	if err != nil {
		return nil, err
	}
	var set struct {
		Keys []jsontext.Value `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil || len(set.Keys) > maxKeys {
		return nil, errors.New("the key set is not usable")
	}
	var keys []jose.JSONWebKey
	for _, raw := range set.Keys {
		// A key of an unknown type must not hide the usable ones.
		var key jose.JSONWebKey
		if err := key.UnmarshalJSON(raw); err == nil && key.Valid() && key.IsPublic() && key.KeyID != "" && (key.Use == "" || key.Use == "sig") {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("the key set holds no signing key")
	}
	return keys, nil
}
