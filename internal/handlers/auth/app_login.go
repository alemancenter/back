package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/handlers/mobile"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
	"golang.org/x/oauth2"
)

// The phone app signs in with Google and Facebook through the browser and the
// callback addresses that are already registered with both. The app's request is
// carried in redirect_to as /__app/<challenge>/<return address>, which no page
// of the site uses, so the site's own sign-in is untouched.

const appRedirectPrefix = "/__app/"

var challengePattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func appRedirect(challenge, back string) string {
	return appRedirectPrefix + challenge + "/" + base64.RawURLEncoding.EncodeToString([]byte(back))
}

func (h *Handler) parseAppRedirect(redirectTo string) (challenge, back string, ok bool) {
	if !strings.HasPrefix(redirectTo, appRedirectPrefix) {
		return "", "", false
	}
	challenge, encoded, _ := strings.Cut(strings.TrimPrefix(redirectTo, appRedirectPrefix), "/")
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || !challengePattern.MatchString(challenge) || !mobile.ReturnAllowed(string(raw), mobile.DevTools(h.cfg)) {
		return "", "", false
	}
	return challenge, string(raw), true
}

// AppLoginStart opens the provider page for the app.
// GET /api/mobile/v1/auth/:provider/start?challenge=&return=
func (h *Handler) AppLoginStart(c *fiber.Ctx) error {
	challenge, back := c.Query("challenge"), c.Query("return")
	dev := mobile.DevTools(h.cfg)
	if !challengePattern.MatchString(challenge) || !mobile.ReturnAllowed(back, dev) {
		return utils.BadRequest(c, "طلب دخول غير صحيح")
	}
	var oauthCfg *oauth2.Config
	provider := c.Params("provider")
	switch provider {
	case "google":
		oauthCfg = h.svc.GetGoogleOAuthConfig()
	case "facebook":
		oauthCfg = h.svc.GetFacebookOAuthConfig()
	default:
		return utils.NotFound(c)
	}
	if oauthCfg.ClientID == "" {
		if dev {
			return h.devLogin(c, provider, challenge, back)
		}
		return utils.NotFound(c)
	}
	state, err := h.beginOAuthFlow(c, appRedirect(challenge, back))
	if err != nil {
		return utils.InternalError(c, "تعذر بدء تسجيل الدخول")
	}
	return c.Redirect(oauthCfg.AuthCodeURL(state))
}

// devLogin stands in for Google and Facebook on a developer's computer, where
// no keys are set. mobile.DevTools keeps it out of production.
func (h *Handler) devLogin(c *fiber.Ctx, provider, challenge, back string) error {
	name := map[string]string{"google": "Google", "facebook": "Facebook"}[provider]
	if c.Query("ok") == "1" {
		return h.finishAppLogin(c, challenge, back, func() (*models.User, error) {
			email := "local." + provider + "@gmail.com"
			if provider == "google" {
				u, _, err := h.svc.LoginOrRegisterGoogleUser(&services.GoogleUserInfo{ID: "local-google", Email: email, Name: "طالب Google تجريبي", VerifiedEmail: true}, true)
				return u, err
			}
			u, _, err := h.svc.LoginOrRegisterFacebookUser(&services.FacebookUserInfo{ID: "local-facebook", Email: email, Name: "طالب Facebook تجريبي"}, true)
			return u, err
		})
	}
	q := url.Values{"challenge": {challenge}, "return": {back}, "ok": {"1"}}
	c.Set("Content-Type", "text/html; charset=utf-8")
	c.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	return c.SendString(`<!doctype html><html lang="ar" dir="rtl"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>دخول تجريبي</title>
<body style="font-family:system-ui;max-width:26rem;margin:15vh auto;padding:1.5rem;text-align:center;line-height:1.8">
<h1 style="font-size:1.3rem">دخول ` + name + ` تجريبي</h1><p>هذه صفحة محلية تحل محل ` + name + ` أثناء التجربة. لا تُرسل أي بيانات.</p>
<a href="?` + html.EscapeString(q.Encode()) + `" style="display:inline-block;background:#1d4ed8;color:#fff;padding:.8rem 2rem;border-radius:.8rem;text-decoration:none;font-weight:700">متابعة كطالب تجريبي</a></body></html>`)
}

// finishAppLogin sends the browser back to the app with a one-time code. No
// session token ever travels in the link.
func (h *Handler) finishAppLogin(c *fiber.Ctx, challenge, back string, login func() (*models.User, error)) error {
	target, err := url.Parse(back)
	if err != nil {
		return utils.BadRequest(c, "طلب دخول غير صحيح")
	}
	send := func(key, value string) error {
		q := target.Query()
		q.Set(key, value)
		target.RawQuery = q.Encode()
		return c.Redirect(target.String())
	}
	user, err := login()
	switch {
	case errors.Is(err, services.ErrRegistrationDisabled):
		return send("error", "registration_disabled")
	case errors.Is(err, services.ErrOAuthEmailUnverified):
		return send("error", "email_required")
	case err != nil || user == nil:
		return send("error", "login_failed")
	case !user.IsActive():
		return send("error", "account_inactive")
	}
	code := services.NewJWTService().GenerateRandomString(32)
	payload, err := json.Marshal(mobile.AppLogin{UserID: user.ID, Challenge: challenge})
	if code == "" || err != nil {
		return send("error", "login_failed")
	}
	rdb := database.Redis()
	if err := rdb.Set(context.Background(), rdb.Key("mobile_login", mobile.Hash(code)), string(payload), 2*time.Minute); err != nil {
		return send("error", "login_failed")
	}
	return send("code", code)
}
