package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/imanjo/fiber-api/internal/config"
)

func providerStub(t *testing.T, replies map[string]string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := replies[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	google, graph := googleTokenInfoURL, facebookGraphURL
	userinfo := googleUserInfoURL
	googleTokenInfoURL, googleUserInfoURL, facebookGraphURL = server.URL+"/tokeninfo", server.URL+"/userinfo", server.URL
	t.Cleanup(func() {
		server.Close()
		googleTokenInfoURL, googleUserInfoURL, facebookGraphURL = google, userinfo, graph
	})
}

func socialHandler() *Handler {
	return &Handler{cfg: &config.Config{
		Google:   config.GoogleConfig{ClientID: "web-client", AllowedClientIDs: []string{"android-client"}},
		Facebook: config.FacebookConfig{AppID: "app-1", AppSecret: "secret"},
	}}
}

func TestGoogleTokenMustBelongToThisApp(t *testing.T) {
	const idToken = "aaa.bbb.ccc"
	cases := []struct {
		name, token, info string
		ok                bool
	}{
		{"web client", "ya29.token", `{"aud":"web-client","sub":"g1","email":"a@b.c","email_verified":"true"}`, true},
		{"android client", "ya29.token", `{"aud":"android-client","sub":"g1","email":"a@b.c","email_verified":"true"}`, true},
		{"another app", "ya29.token", `{"aud":"evil-client","sub":"g1","email":"a@b.c","email_verified":"true"}`, false},
		{"no audience", "ya29.token", `{"sub":"g1","email":"a@b.c","email_verified":"true"}`, false},
		{"id token", idToken, `{"iss":"https://accounts.google.com","aud":"web-client","sub":"g1","email":"a@b.c","email_verified":"true","name":"A"}`, true},
		{"id token of another app", idToken, `{"iss":"https://accounts.google.com","aud":"evil","sub":"g1","email":"a@b.c","email_verified":"true"}`, false},
		{"id token of another issuer", idToken, `{"iss":"https://evil.example","aud":"web-client","sub":"g1","email":"a@b.c","email_verified":"true"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			providerStub(t, map[string]string{"/tokeninfo": tc.info, "/userinfo": `{"id":"g1","email":"a@b.c","verified_email":true,"name":"A"}`})
			info, err := socialHandler().verifyGoogleToken(tc.token)
			if (err == nil) != tc.ok {
				t.Fatalf("err=%v", err)
			}
			if tc.ok && (info.ID != "g1" || info.Email != "a@b.c" || !info.VerifiedEmail) {
				t.Fatalf("info=%+v", info)
			}
		})
	}
}

func TestFacebookTokenMustBelongToThisApp(t *testing.T) {
	me := `{"id":"f1","name":"A","email":"a@b.c"}`
	cases := []struct {
		name, debug string
		ok          bool
	}{
		{"this app", `{"data":{"app_id":"app-1","is_valid":true,"user_id":"f1","type":"USER"}}`, true},
		{"another app", `{"data":{"app_id":"evil","is_valid":true,"user_id":"f1","type":"USER"}}`, false},
		{"expired", `{"data":{"app_id":"app-1","is_valid":false,"user_id":"f1","type":"USER"}}`, false},
		{"another person", `{"data":{"app_id":"app-1","is_valid":true,"user_id":"f2","type":"USER"}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			providerStub(t, map[string]string{"/debug_token": tc.debug, "/me": me})
			_, err := socialHandler().verifyFacebookToken("token")
			if (err == nil) != tc.ok {
				t.Fatalf("err=%v", err)
			}
		})
	}
	h := socialHandler()
	h.cfg.Facebook = config.FacebookConfig{}
	if _, err := h.verifyFacebookToken("token"); err == nil {
		t.Fatal("an unconfigured app must reject every token")
	}
}
