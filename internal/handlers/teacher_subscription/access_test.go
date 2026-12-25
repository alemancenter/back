package teacher_subscription

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/services"
)

type stubService struct {
	services.TeacherSubscriptionService
	toggled *bool
	updated bool
}

func (s *stubService) Access(uint) (*services.TeacherAccessResult, error) {
	return &services.TeacherAccessResult{}, nil
}

func (s *stubService) AdminSetPremiumVaultFileActive(_ database.CountryID, _ uint, active bool, _ uint) (*services.TeacherPremiumVaultFileResponse, error) {
	s.toggled = &active
	return &services.TeacherPremiumVaultFileResponse{}, nil
}

func (s *stubService) AdminUpdatePremiumVaultFile(database.CountryID, uint, services.TeacherPremiumVaultCreateRequest, *bool, uint) (*services.TeacherPremiumVaultFileResponse, error) {
	s.updated = true
	return &services.TeacherPremiumVaultFileResponse{}, nil
}

func appWithUser(user *models.User) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if user != nil {
			c.Locals("user", user)
		}
		return c.Next()
	})
	return app
}

func TestNonSubscriberGetsForbiddenNotServerError(t *testing.T) {
	h := New(&stubService{})
	app := appWithUser(&models.User{ID: 4})
	app.Get("/workspace", h.Workspace)
	resp, err := app.Test(httptest.NewRequest("GET", "/workspace", nil))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("got %d, want 403", resp.StatusCode)
	}
}

func TestDisableAndEnableOnlyToggle(t *testing.T) {
	for _, tc := range []struct {
		url, body string
		want      bool
	}{{"/files/7/disable", "", false}, {"/files/7?active=true", "", true}, {"/files/7?active=true", "{}", true}} {
		svc := &stubService{}
		h := New(svc)
		app := appWithUser(&models.User{ID: 2})
		app.Post("/files/:id", h.AdminUpdatePremiumVaultFile)
		app.Post("/files/:id/disable", h.AdminDisablePremiumVaultFile)
		req := httptest.NewRequest("POST", tc.url, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 || svc.updated || svc.toggled == nil || *svc.toggled != tc.want {
			t.Fatalf("%s: status=%d updated=%v toggled=%v", tc.url, resp.StatusCode, svc.updated, svc.toggled)
		}
	}
}
