package middleware

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/config"
)

type fakeCounter struct {
	counts map[string]int64
	err    error
}

func (f *fakeCounter) hit(key string, _ time.Duration) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.counts[key]++
	return f.counts[key], nil
}

func rateLimitedApp(t *testing.T, counter *fakeCounter, mutate func(*config.Config)) *fiber.App {
	t.Helper()
	original := countFrontendRequest
	countFrontendRequest = counter.hit
	t.Cleanup(func() { countFrontendRequest = original })

	cfg := testFrontendGuardConfig()
	cfg.Frontend.RateLimit = true
	cfg.Frontend.RateLimitMax = 2
	cfg.Frontend.RateLimitWindow = 60
	cfg.Frontend.ProxyRateLimitMax = 4
	if mutate != nil {
		mutate(cfg)
	}
	app := fiber.New()
	app.Get("/api/articles", frontendGuard(cfg), func(c *fiber.Ctx) error {
		return c.SendStatus(fiber.StatusNoContent)
	})
	return app
}

func hitArticles(t *testing.T, app *fiber.App, ip string, withKey bool) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/articles", nil)
	req.Host = "backend.internal"
	req.Header.Set("X-Forwarded-For", ip)
	if withKey {
		req.Header.Set("X-Frontend-Key", "frontend-secret")
	} else {
		req.Header.Set("Authorization", "Bearer x")
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func TestFrontendRateLimitStopsRequestsOverTheLimit(t *testing.T) {
	app := rateLimitedApp(t, &fakeCounter{counts: map[string]int64{}}, nil)
	for i := 0; i < 2; i++ {
		if got := hitArticles(t, app, "198.51.100.10", false); got != fiber.StatusNoContent {
			t.Fatalf("request %d: got %d", i+1, got)
		}
	}
	if got := hitArticles(t, app, "198.51.100.10", false); got != fiber.StatusTooManyRequests {
		t.Fatalf("third request must be rejected, got %d", got)
	}
	if got := hitArticles(t, app, "198.51.100.11", false); got != fiber.StatusNoContent {
		t.Fatalf("another visitor must not be affected, got %d", got)
	}
}

func TestFrontendRateLimitUsesHigherCeilingForSiteTraffic(t *testing.T) {
	app := rateLimitedApp(t, &fakeCounter{counts: map[string]int64{}}, nil)
	for i := 0; i < 4; i++ {
		if got := hitArticles(t, app, "198.51.100.10", true); got != fiber.StatusNoContent {
			t.Fatalf("request %d: got %d", i+1, got)
		}
	}
	if got := hitArticles(t, app, "198.51.100.10", true); got != fiber.StatusTooManyRequests {
		t.Fatalf("fifth request must be rejected, got %d", got)
	}
}

// If Astro reaches the API without a visitor address, every visitor shares the
// server's own IP. Limiting that shared bucket would take the whole site down.
func TestFrontendRateLimitSkipsTheServersOwnAddress(t *testing.T) {
	app := rateLimitedApp(t, &fakeCounter{counts: map[string]int64{}}, func(c *config.Config) {
		c.App.TrustedProxies = []string{"203.0.113.7"}
	})
	for i := 0; i < 10; i++ {
		if got := hitArticles(t, app, "203.0.113.7", true); got != fiber.StatusNoContent {
			t.Fatalf("request %d: got %d", i+1, got)
		}
	}
}

func TestFrontendRateLimitStaysOpenWhenRedisIsDown(t *testing.T) {
	app := rateLimitedApp(t, &fakeCounter{err: errors.New("redis down")}, nil)
	if got := hitArticles(t, app, "198.51.100.10", true); got != fiber.StatusNoContent {
		t.Fatalf("redis outage must not take public pages down, got %d", got)
	}
}
