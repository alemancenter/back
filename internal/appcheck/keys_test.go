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
	for i := 0; hits.Load() < 2 && i < 100; i++ {
		time.Sleep(10 * time.Millisecond) // the refresh runs in the background
	}
	if hits.Load() != 2 {
		t.Fatalf("an outage caused %d fetches, want 2", hits.Load())
	}
}

func TestFailedFirstFetchIsRetriedSoon(t *testing.T) {
	keys, _, fail := keyServer(t)
	now := time.Now()
	keys.now = func() time.Time { return now }
	fail.Store(true)
	if _, err := keys.Key(context.Background(), "k1"); err == nil {
		t.Fatal("got a key from a failing server")
	}
	fail.Store(false)
	now = now.Add(11 * time.Second)
	if _, err := keys.Key(context.Background(), "k1"); err != nil {
		t.Fatalf("still locked out: %v", err)
	}
}

func TestKnownKeyNeverWaitsForRefresh(t *testing.T) {
	release := make(chan struct{})
	keys, _, _ := keyServer(t)
	_, _ = keys.Key(context.Background(), "k1")
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer slow.Close()
	defer close(release)
	keys.url = slow.URL
	later := time.Now().Add(7 * time.Hour)
	keys.now = func() time.Time { return later }
	start := time.Now()
	for range 3 {
		if _, err := keys.Key(context.Background(), "k1"); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("waited %v", d)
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
