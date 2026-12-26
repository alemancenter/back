package appcheck

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"sync"
	"time"
)

// DefaultJWKSURL publishes the keys Firebase signs App Check tokens with.
const DefaultJWKSURL = "https://firebaseappcheck.googleapis.com/v1/jwks"

const (
	keysMaxAge    = 6 * time.Hour
	keysRetryWait = 5 * time.Minute
	fetchTimeout  = 5 * time.Second
)

// KeySource finds the public key a token names in its header.
type KeySource interface {
	Key(ctx context.Context, kid string) (*rsa.PublicKey, error)
}

// RemoteKeys caches a JWKS document. It asks the network at most once per
// keysRetryWait after the first attempt, whatever callers send, and keeps
// serving the last known keys while the network is down.
type RemoteKeys struct {
	url    string
	client *http.Client
	now    func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetched   time.Time
	attempted time.Time
}

func NewRemoteKeys(url string, client *http.Client) *RemoteKeys {
	return &RemoteKeys{url: url, client: client, now: time.Now}
}

func (r *RemoteKeys) Key(_ context.Context, kid string) (*rsa.PublicKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	key := r.keys[kid]
	stale := key == nil || now.Sub(r.fetched) > keysMaxAge
	if stale && (r.attempted.IsZero() || now.Sub(r.attempted) >= keysRetryWait) {
		r.attempted = now
		// Not tied to the caller: one cancelled request must not leave every
		// other one waiting keysRetryWait for the next attempt.
		keys, err := r.fetch()
		if err == nil {
			r.keys, r.fetched = keys, now
			key = keys[kid]
		} else if key == nil {
			return nil, fmt.Errorf("fetch App Check keys: %w", err)
		}
	}
	if key == nil {
		return nil, errors.New("unknown App Check key")
	}
	return key, nil
}

func (r *RemoteKeys) fetch() (map[string]*rsa.PublicKey, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var doc struct {
		Keys []struct{ Kty, Kid, N, E string }
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&doc); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil || len(n) == 0 || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return nil, errors.New("no RSA keys in response")
	}
	return keys, nil
}
