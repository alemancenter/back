package services

import (
	"errors"
	"testing"
	"time"

	"github.com/imanjo/fiber-api/internal/models"
	"gorm.io/gorm"
)

func preRegistered(t *testing.T, verified bool) *models.User {
	t.Helper()
	u := &models.User{ID: 9, Email: "victim@example.com", Status: "active", AuthVersion: 3}
	if err := u.HashPassword("attacker-password"); err != nil {
		t.Fatal(err)
	}
	if verified {
		now := time.Now()
		u.EmailVerifiedAt = &now
	}
	return u
}

func TestOAuthLinkRevokesPasswordOfUnverifiedAccount(t *testing.T) {
	u := preRegistered(t, false)
	if !secureUnverifiedAccountOnOAuthLink(u, "random-replacement-password") {
		t.Fatal("expected the account to change")
	}
	if u.CheckPassword("attacker-password") {
		t.Fatal("the earlier password still works")
	}
	if u.AuthVersion != 4 {
		t.Fatalf("earlier sessions not revoked: auth_version=%d", u.AuthVersion)
	}
	if u.EmailVerifiedAt == nil {
		t.Fatal("email should now be verified")
	}
}

func TestOAuthLinkKeepsVerifiedAccountPassword(t *testing.T) {
	u := preRegistered(t, true)
	if secureUnverifiedAccountOnOAuthLink(u, "random-replacement-password") {
		t.Fatal("verified account must not change")
	}
	if !u.CheckPassword("attacker-password") || u.AuthVersion != 3 {
		t.Fatal("verified account was modified")
	}
}

func TestGoogleLoginRequiresVerifiedEmail(t *testing.T) {
	svc := setupTestAuthService(t, &MockUserRepository{})
	_, _, err := svc.LoginOrRegisterGoogleUser(&GoogleUserInfo{ID: "g1", Email: "victim@example.com"}, false)
	if err != ErrOAuthEmailUnverified {
		t.Fatalf("got %v", err)
	}
}

type oauthRepo struct {
	MockUserRepository
	byGoogle, byFacebook, byEmail map[string]*models.User
	created                       *models.User
}

func find(m map[string]*models.User, key string) (*models.User, error) {
	if u, ok := m[key]; ok && key != "" {
		return u, nil
	}
	return nil, gorm.ErrRecordNotFound
}
func (r *oauthRepo) FindByGoogleID(id string) (*models.User, error)   { return find(r.byGoogle, id) }
func (r *oauthRepo) FindByFacebookID(id string) (*models.User, error) { return find(r.byFacebook, id) }
func (r *oauthRepo) FindByEmail(email string) (*models.User, error)   { return find(r.byEmail, email) }
func (r *oauthRepo) Create(u *models.User) error                      { r.created = u; return errStop }

var errStop = errors.New("stop before default role needs a database")

func TestSocialSignupCreatesActivatedAccount(t *testing.T) {
	for name, login := range map[string]func(AuthService) error{
		"google": func(s AuthService) error {
			_, _, err := s.LoginOrRegisterGoogleUser(&GoogleUserInfo{ID: "g1", Email: "New@Example.com", Name: "New User", VerifiedEmail: true}, true)
			return err
		},
		"facebook": func(s AuthService) error {
			_, _, err := s.LoginOrRegisterFacebookUser(&FacebookUserInfo{ID: "f1", Email: "New@Example.com", Name: "New User"}, true)
			return err
		},
	} {
		repo := &oauthRepo{}
		if err := login(setupTestAuthService(t, repo)); err != errStop {
			t.Fatalf("%s: %v", name, err)
		}
		if repo.created == nil || repo.created.EmailVerifiedAt == nil || repo.created.Status != "active" || repo.created.Email != "new@example.com" {
			t.Fatalf("%s: account not activated: %+v", name, repo.created)
		}
	}
}

func TestLinkedFacebookUserCanLogInWithoutEmail(t *testing.T) {
	u := preRegistered(t, true)
	id := "f1"
	u.FacebookID = &id
	svc := setupTestAuthService(t, &oauthRepo{byFacebook: map[string]*models.User{"f1": u}})
	got, token, err := svc.LoginOrRegisterFacebookUser(&FacebookUserInfo{ID: "f1"}, true)
	if err != nil || token == "" || got.ID != u.ID {
		t.Fatalf("user=%v err=%v", got, err)
	}
}

func TestNewFacebookUserWithoutEmailIsTold(t *testing.T) {
	_, _, err := setupTestAuthService(t, &oauthRepo{}).LoginOrRegisterFacebookUser(&FacebookUserInfo{ID: "f2"}, true)
	if err != ErrOAuthEmailUnverified {
		t.Fatalf("got %v", err)
	}
}

func TestProviderIDWinsOverEmail(t *testing.T) {
	linked, other := preRegistered(t, true), preRegistered(t, true)
	id := "g1"
	linked.ID, linked.GoogleID, linked.Email = 20, &id, "old@example.com"
	other.ID, other.Email = 10, "new@example.com"
	svc := setupTestAuthService(t, &oauthRepo{byGoogle: map[string]*models.User{"g1": linked}, byEmail: map[string]*models.User{"new@example.com": other}})
	got, _, err := svc.LoginOrRegisterGoogleUser(&GoogleUserInfo{ID: "g1", Email: "new@example.com", VerifiedEmail: true}, true)
	if err != nil || got.ID != 20 {
		t.Fatalf("got %+v err=%v", got, err)
	}
}
