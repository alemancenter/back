package users

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/imanjo/fiber-api/internal/models"
)

func fullUser() models.User {
	phone, google := "0790000000", "g-1"
	return models.User{ID: 2, Name: "Admin Two", Email: "admin@test.local", Phone: &phone, GoogleID: &google,
		Roles: []models.Role{{ID: 2, Name: "Admin"}}}
}

func TestTeamCardsCarryNoContactData(t *testing.T) {
	raw, _ := json.Marshal(teamMembers([]models.User{fullUser()}, "https://x/storage", ""))
	body := string(raw)
	for _, secret := range []string{"admin@test.local", "0790000000", "g-1", "status"} {
		if strings.Contains(body, secret) {
			t.Errorf("team response leaks %q: %s", secret, body)
		}
	}
	if !strings.Contains(body, "Admin Two") {
		t.Fatalf("name missing: %s", body)
	}
}

func TestMemberSearchHidesEmailUnlessCallerManagesUsers(t *testing.T) {
	member := &models.User{ID: 4}
	manager := &models.User{ID: 3, Permissions: []models.Permission{{Name: "manage users"}}}
	raw, _ := json.Marshal(searchResults([]models.User{fullUser()}, member))
	if strings.Contains(string(raw), "admin@test.local") {
		t.Fatalf("member sees email: %s", raw)
	}
	raw, _ = json.Marshal(searchResults([]models.User{fullUser()}, manager))
	if !strings.Contains(string(raw), "admin@test.local") {
		t.Fatalf("manager lost email: %s", raw)
	}
}
