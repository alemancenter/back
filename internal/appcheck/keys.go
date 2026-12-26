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
	keysMaxAge     = 6 * time.Hour
	keysRetryWait  = 5 * time.Minute  // after a good fetch, for unknown keys
	keysFailedWait = 10 * time.Second // after a failed one
	fetchTimeout   = 5 * time.Second
)

// KeySource finds the public key a token names in its header.
type KeySource interface {
	Key(ctx context.Context, kid string) (*rsa.PublicKey, error)
}

// RemoteKeys caches a JWKS document. A known key is always answered at once and
// refreshed in the background; only an unknown one waits for the network. One
// fetch runs at a time, spaced out whatever callers send.
type RemoteKeys struct {
	url    string
	client *http.Client
	now    func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetched   time.Time
	attempted time.Time
	lastErr   error
	inflight  chan struct{} // closed when the running fetch ends
}

func NewRemoteKeys(url string, client *http.Client) *RemoteKeys {
	return &RemoteKeys{url: url, client: client, now: time.Now}
}

func (r *RemoteKeys) Key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	r.mu.Lock()
	now := r.now()
	key := r.keys[kid]
	wait := keysRetryWait
	if r.lastErr != nil {
		wait = keysFailedWait
	}
	if (key == nil || now.Sub(r.fetched) > keysMaxAge) && r.inflight == nil && now.Sub(r.attempted) >= wait {
		r.attempted = now
		r.inflight = make(chan struct{})
		go r.refresh(now, r.inflight)
	}
	running := r.inflight
	r.mu.Unlock()

	if key != nil {
		return key, nil
	}
	if running != nil {
		select {
		case <-running:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if key = r.keys[kid]; key != nil {
		return key, nil
	}
	if r.lastErr != nil {
		return nil, fmt.Errorf("fetch App Check keys: %w", r.lastErr)
	}
	return nil, errors.New("unknown App Check key")
}

// refresh is not tied to a caller, so a cancelled request cannot waste the
// attempt for everyone else.
func (r *RemoteKeys) refresh(now time.Time, done chan struct{}) {
	keys, err := r.fetch()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastErr = err
	if err == nil {
		r.keys, r.fetched = keys, now
	}
	r.inflight = nil
	close(done)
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
