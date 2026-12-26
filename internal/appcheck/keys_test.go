package appcheck

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func keyServer(t *testing.T) (keys *RemoteKeys, hits *atomic.Int32, fail *atomic.Bool) {
	t.Helper()
	hits, fail = &atomic.Int32{}, &atomic.Bool{}
	pub := newKey(t).PublicKey
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		b64 := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "kid": "k1", "n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes())},
			{"kty": "EC", "kid": "ec"},
		}})
	}))
	t.Cleanup(srv.Close)
	return NewRemoteKeys(srv.URL, srv.Client()), hits, fail
}

func TestKeysAreCached(t *testing.T) {
	keys, hits, _ := keyServer(t)
	for range 50 {
		if k, err := keys.Key(context.Background(), "k1"); err != nil || k == nil {
			t.Fatal(err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("fetched %d times", hits.Load())
	}
}

func TestUnknownKidRefetchesOncePerFiveMinutes(t *testing.T) {
	keys, hits, _ := keyServer(t)
	now := time.Now()
	keys.now = func() time.Time { return now }
	_, _ = keys.Key(context.Background(), "k1")
	now = now.Add(6 * time.Minute)
	for i := range 50 {
		if _, err := keys.Key(context.Background(), fmt.Sprintf("bad-%d", i)); err == nil {
			t.Fatal("unknown kid accepted")
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("fetched %d times, want 2", hits.Load())
	}
}

func TestStaleKeysSurviveFetchFailure(t *testing.T) {
	keys, hits, fail := keyServer(t)
	now := time.Now()
	keys.now = func() time.Time { return now }
	_, _ = keys.Key(context.Background(), "k1")
	fail.Store(true)
	now = now.Add(7 * time.Hour)
	for range 20 {
		if _, err := keys.Key(context.Background(), "k1"); err != nil {
			t.Fatalf("lost the known key: %v", err)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("an outage caused %d fetches, want 2", hits.Load())
	}
}

func TestConcurrentAccess(t *testing.T) {
	keys, hits, _ := keyServer(t)
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := keys.Key(context.Background(), "k1"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatalf("fetched %d times", hits.Load())
	}
}
