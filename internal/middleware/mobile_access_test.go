package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/services"
)

type fakeVerifier struct{}

func (fakeVerifier) Verify(_ context.Context, token string) (string, error) {
	if token == "good" {
		return "app", nil
	}
	return "", errors.New("bad token")
}

func mobileTestConfig(mode string) *config.Config {
	cfg := testFrontendGuardConfig()
	cfg.Mobile = config.MobileConfig{AppCheckMode: mode, ProjectNumber: "1", AppIDs: []string{"app"}, GuestRateMax: 600, UserRateMax: 120}
	return cfg
}

func mobileTestApp(cfg *config.Config, v tokenVerifier) *fiber.App {
	app := fiber.New(fiber.Config{ProxyHeader: "X-Test-IP"})
	app.Use("/api", frontendGuardWith(cfg, v), func(c *fiber.Ctx) error {
		if ct, _ := c.Locals("client_type").(string); ct != "" {
			c.Set("X-Client-Type", ct)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	return app
}

func mobileRequest(t *testing.T, app *fiber.App, path string, headers map[string]string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "api.imanjo.com"
	req.Header.Set("X-Test-IP", "198.51.100.10")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestMobileAppAccess(t *testing.T) {
	cases := []struct {
		mode, token, path string
		want              int
	}{
		{"off", "good", "/api/articles", 404},
		{"", "good", "/api/articles", 404},
		{"typo", "good", "/api/articles", 404},
		{"enforce", "", "/api/articles", 404},
		{"enforce", "bad", "/api/articles", 403},
		{"enforce", "good", "/api/articles", 204},
		{"enforce", "good", "/api/dashboard/users", 404},
		{"enforce", "bad", "/api/dashboard/users", 404},
		{"off", "bad", "/api/articles", 404},
		{"monitor", "bad", "/api/articles", 204},
		{"monitor", "", "/api/articles", 404},
		{"monitor", "bad", "/api/dashboard/users", 404},
	}
	for _, tc := range cases {
		t.Run(tc.mode+"/"+tc.token+tc.path, func(t *testing.T) {
			headers := map[string]string{}
			if tc.token != "" {
				headers["X-Firebase-AppCheck"] = tc.token
			}
			resp := mobileRequest(t, mobileTestApp(mobileTestConfig(tc.mode), fakeVerifier{}), tc.path, headers)
			if resp.StatusCode != tc.want {
				t.Fatalf("status %d, want %d", resp.StatusCode, tc.want)
			}
			if tc.want == 204 && resp.Header.Get("X-Client-Type") != "mobile_app" {
				t.Fatalf("client type %q", resp.Header.Get("X-Client-Type"))
			}
		})
	}
}

func TestIncompleteAppCheckConfigDisablesOnlyTheApp(t *testing.T) {
	for _, m := range []config.MobileConfig{
		{AppCheckMode: "enforce", AppIDs: []string{"app"}},
		{AppCheckMode: "monitor", ProjectNumber: "1", AppIDs: []string{""}},
	} {
		cfg := testFrontendGuardConfig()
		cfg.Mobile = m
		if v := newMobileVerifier(cfg); v != nil {
			t.Fatalf("verifier created from %+v", m)
		}
		app := mobileTestApp(cfg, nil)
		if s := mobileRequest(t, app, "/api/articles", map[string]string{"X-Firebase-AppCheck": "good"}).StatusCode; s != 404 {
			t.Fatalf("app got %d", s)
		}
		if s := mobileRequest(t, app, "/api/articles", map[string]string{"X-Frontend-Key": "frontend-secret"}).StatusCode; s != 204 {
			t.Fatalf("site got %d", s)
		}
	}
}

// countKeys replaces the Redis counter and returns the counts per key.
func countKeys(t *testing.T) map[string]int64 {
	t.Helper()
	counts := map[string]int64{}
	old := countFrontendRequest
	countFrontendRequest = func(key string, _ time.Duration) (int64, error) {
		counts[key]++
		return counts[key], nil
	}
	t.Cleanup(func() { countFrontendRequest = old })
	return counts
}

func limitedMobileConfig() *config.Config {
	cfg := mobileTestConfig("enforce")
	cfg.Frontend.RateLimit = true
	cfg.Frontend.RateLimitMax = 100
	cfg.Frontend.ProxyRateLimitMax = 1200
	cfg.Frontend.RateLimitWindow = 60
	return cfg
}

func TestSchoolSharesOneIP(t *testing.T) {
	countKeys(t)
	app := mobileTestApp(limitedMobileConfig(), fakeVerifier{})
	for i := 1; i <= 601; i++ {
		want := 204
		if i == 601 {
			want = 429
		}
		if s := mobileRequest(t, app, "/api/articles", map[string]string{"X-Firebase-AppCheck": "good"}).StatusCode; s != want {
			t.Fatalf("request %d: %d, want %d", i, s, want)
		}
	}
}

func bearer(t *testing.T, id uint) string {
	t.Helper()
	tok, err := services.NewJWTService().GenerateToken(id, "s@example.com")
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + tok
}

func TestSignedInUserHasOwnBucket(t *testing.T) {
	t.Setenv("APP_ENV", "test")
	countKeys(t)
	app := mobileTestApp(limitedMobileConfig(), fakeVerifier{})
	first, second := bearer(t, 7), bearer(t, 8)
	send := func(auth string) int {
		return mobileRequest(t, app, "/api/articles", map[string]string{"X-Firebase-AppCheck": "good", "Authorization": auth}).StatusCode
	}
	for i := range 120 {
		if s := send(first); s != 204 {
			t.Fatalf("request %d: %d", i+1, s)
		}
	}
	if s := send(first); s != 429 {
		t.Fatalf("request 121: %d", s)
	}
	if s := send(second); s != 204 {
		t.Fatalf("a second student was blocked: %d", s)
	}
}

func TestInvalidBearerCountsAsGuest(t *testing.T) {
	t.Setenv("APP_ENV", "test")
	counts := countKeys(t)
	app := mobileTestApp(limitedMobileConfig(), fakeVerifier{})
	for _, auth := range []string{"Bearer junk1", "Bearer junk2", ""} {
		mobileRequest(t, app, "/api/articles", map[string]string{"X-Firebase-AppCheck": "good", "Authorization": auth})
	}
	if len(counts) != 1 {
		t.Fatalf("invalid tokens created buckets: %v", counts)
	}
}

func TestWebsiteLimitUnchanged(t *testing.T) {
	counts := countKeys(t)
	resp := mobileRequest(t, mobileTestApp(limitedMobileConfig(), fakeVerifier{}), "/api/articles", map[string]string{"X-Frontend-Key": "frontend-secret"})
	if got := resp.Header.Get("X-RateLimit-Limit"); got != "1200" {
		t.Fatalf("site limit %q", got)
	}
	if counts["jo:198.51.100.10:/api/articles"] != 1 {
		t.Fatalf("site bucket changed: %v", counts)
	}
}
