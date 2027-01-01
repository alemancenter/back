package middleware

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/config"
)

type onlyGood struct{}

func (onlyGood) Verify(_ context.Context, token string) (string, error) {
	if token == "good" {
		return "app", nil
	}
	return "", errors.New("bad token")
}

func TestAppCheckGate(t *testing.T) {
	for _, tc := range []struct {
		env, mode, token string
		verifier         tokenVerifier
		want             int
	}{
		{"local", "off", "", nil, 200},
		{"production", "off", "", nil, 404},
		{"production", "", "good", nil, 404},
		{"production", "enforce", "", onlyGood{}, 404},
		{"production", "enforce", "bad", onlyGood{}, 403},
		{"production", "enforce", "good", onlyGood{}, 200},
		{"production", "enforce", "good", nil, 404}, // switched on but not configured
		{"production", "monitor", "bad", onlyGood{}, 200},
		{"production", "monitor", "", onlyGood{}, 404},
		{"local", "enforce", "", onlyGood{}, 404},
	} {
		cfg := &config.Config{}
		cfg.App.Env, cfg.Mobile.AppCheckMode = tc.env, tc.mode
		app := fiber.New()
		app.Get("/", appCheckGate(cfg, tc.verifier), func(c *fiber.Ctx) error { return c.SendStatus(200) })
		req := httptest.NewRequest("GET", "/", nil)
		if tc.token != "" {
			req.Header.Set(appCheckHeader, tc.token)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != tc.want {
			t.Errorf("%+v: got %d", tc, res.StatusCode)
		}
	}
}
