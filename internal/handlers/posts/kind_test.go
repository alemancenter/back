package posts

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/stretchr/testify/assert"
)

type listSpy struct {
	services.PostService
	kind string
}

func (s *listSpy) List(_ database.CountryID, f *models.PostFilter, _, _ int) ([]models.Post, int64, error) {
	s.kind = f.Kind
	return nil, 0, nil
}

// News must not slip into the pages that list posts today, so it is only
// returned when asked for.
func TestListKind(t *testing.T) {
	spy := &listSpy{}
	h := New(spy)
	app := fiber.New()
	app.Get("/public", h.List)
	app.Get("/dash", h.DashboardList)
	for query, want := range map[string]string{
		"": models.PostKindPost, "?kind=post": models.PostKindPost, "?kind=news": models.PostKindNews,
		"?kind=all": "", "?kind=x": models.PostKindPost,
	} {
		for _, path := range []string{"/public", "/dash"} {
			spy.kind = "unset"
			res, err := app.Test(httptest.NewRequest("GET", path+query, nil))
			assert.NoError(t, err)
			assert.Equal(t, 200, res.StatusCode)
			assert.Equal(t, want, spy.kind, path+query)
		}
	}
}
