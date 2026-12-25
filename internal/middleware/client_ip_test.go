package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/utils"
)

func TestCanonicalClientIP(t *testing.T) {
	cfg := testFrontendGuardConfig()
	cfg.App.TrustedProxies = []string{"127.0.0.1", "203.0.113.7"}
	app := fiber.New()
	app.Use(canonicalClientIP(cfg))
	app.Get("/", func(c *fiber.Ctx) error { return c.SendString(utils.GetClientIP(c)) })

	cases := []struct{ name, key, realIP, xff, want string }{
		{"site call through public API host keeps the visitor", "frontend-secret", "203.0.113.7", "198.51.100.10, 203.0.113.7", "198.51.100.10"},
		{"wrong key cannot choose its address", "wrong", "203.0.113.7", "198.51.100.10", "203.0.113.7"},
		{"key from an unknown server cannot choose its address", "frontend-secret", "192.0.2.50", "198.51.100.10", "192.0.2.50"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("X-Frontend-Key", tc.key)
			req.Header.Set("X-Real-IP", tc.realIP)
			req.Header.Set("X-Forwarded-For", tc.xff)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			if string(body) != tc.want {
				t.Fatalf("got %q, want %q", body, tc.want)
			}
		})
	}
}
