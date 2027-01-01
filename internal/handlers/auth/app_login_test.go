package auth

import (
	"strings"
	"testing"

	"github.com/imanjo/fiber-api/internal/config"
)

// The website shares its Google and Facebook callbacks with the app. Nothing the
// website sends may be taken for an app sign-in.
func TestWebsiteSignInIsNotTakenForTheApp(t *testing.T) {
	h := &Handler{cfg: &config.Config{App: config.AppConfig{Env: "production", URL: "https://api.imanjo.com"}}}
	for _, to := range []string{"", "/", "/jo", "/dashboard", "/jo/posts/5?x=/__app/", "https://imanjo.com/__app/", "/__application"} {
		if _, _, ok := h.parseAppRedirect(sanitizeOAuthRedirectTo(to)); ok {
			t.Errorf("website redirect %q was read as the app's", to)
		}
	}
	challenge := strings.Repeat("a", 64)
	if _, back, ok := h.parseAppRedirect(sanitizeOAuthRedirectTo(appRedirect(challenge, "imanjo://auth"))); !ok || back != "imanjo://auth" {
		t.Error("the app's own sign-in is not recognised")
	}
	if _, _, ok := h.parseAppRedirect(appRedirect(challenge, "https://evil.example/")); ok {
		t.Error("a foreign return address was accepted in production")
	}
}
