package services

import (
	"testing"

	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/utils"
	"github.com/stretchr/testify/assert"
)

func setPostTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("JWT_SECRET", "test_secret_key_12345678901234567890")
	t.Setenv("DB_HOST_JO", "localhost")
	t.Setenv("DB_NAME_JO", "test_db")
	t.Setenv("DB_USER_JO", "root")
	t.Setenv("APP_URL", "http://localhost")
	t.Setenv("FRONTEND_URL", "http://localhost:3000")
}

func TestCreatePostRequestKind(t *testing.T) {
	valid := func(kind string, category uint) bool {
		return utils.Validate(CreatePostRequest{
			Title: "عنوان", Content: "نص", Kind: kind, CategoryID: category,
		}) == nil
	}
	assert.True(t, valid("", 3), "a post as before")
	assert.True(t, valid("post", 3))
	assert.False(t, valid("", 0), "a post still needs its section")
	assert.False(t, valid("post", 0))
	assert.True(t, valid("news", 0), "news may stand without a section")
	assert.True(t, valid("news", 3))
	assert.False(t, valid("other", 3))
}

func TestPostService_Kind(t *testing.T) {
	setPostTestEnv(t)
	repo := &MockPostRepository{}
	svc := NewPostService(repo, nil, nil)
	var saved *models.Post
	repo.CreateFunc = func(_ database.CountryID, post *models.Post) error { saved = post; return nil }

	for kind, want := range map[string]string{"": models.PostKindPost, "news": models.PostKindNews} {
		_, _, err := svc.Create(database.CountryJordan, "jo", nil, &CreatePostRequest{Title: "خبر", Content: "نص", Kind: kind}, "")
		assert.NoError(t, err)
		assert.Equal(t, want, saved.Kind)
		assert.Nil(t, saved.CategoryID)
	}

	_, _, err := svc.Create(database.CountryJordan, "jo", nil, &CreatePostRequest{Title: "خبر", Content: "نص", Kind: "news", CategoryID: 3}, "")
	assert.NoError(t, err)
	assert.Nil(t, saved.CategoryID, "news never gets a section")
}

func TestPostService_UpdateSection(t *testing.T) {
	setPostTestEnv(t)
	repo := &MockPostRepository{}
	svc := NewPostService(repo, nil, nil)
	section, none := uint(4), uint(0)
	for _, tc := range []struct {
		kind string
		want *uint
	}{{models.PostKindNews, nil}, {models.PostKindPost, &section}} {
		repo.FindByIDFunc = func(database.CountryID, uint64) (*models.Post, error) {
			return &models.Post{ID: 1, Title: "خبر", Kind: tc.kind, CategoryID: &section}, nil
		}
		post, _, err := svc.Update(database.CountryJordan, 1, &UpdatePostRequest{CategoryID: &none}, 0, true)
		assert.NoError(t, err)
		assert.Equal(t, tc.want, post.CategoryID, "an empty section is removed from news only")
		assert.Equal(t, tc.kind, post.Kind)
	}

	repo.FindByIDFunc = func(database.CountryID, uint64) (*models.Post, error) {
		return &models.Post{ID: 1, Title: "خبر", Kind: models.PostKindNews, CategoryID: &section}, nil
	}
	post, _, err := svc.Update(database.CountryJordan, 1, &UpdatePostRequest{CategoryID: &section}, 0, true)
	assert.NoError(t, err)
	assert.Nil(t, post.CategoryID, "a section sent by an older form is ignored")
}
