package auth

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
)

// Provider endpoints. Variables so tests can point them at a local server.
var (
	googleTokenInfoURL = "https://oauth2.googleapis.com/tokeninfo"
	googleUserInfoURL  = "https://www.googleapis.com/oauth2/v2/userinfo"
	facebookGraphURL   = "https://graph.facebook.com/v26.0"
)

var (
	errForeignToken  = errors.New("token was not issued for this application")
	errProviderReply = errors.New("identity provider rejected the token")
)

// TokenRequest carries a token obtained by an app through the Google or
// Facebook SDK. For Google it may be an access token or an ID token.
type TokenRequest struct {
	Token string `json:"token" validate:"required"`
}

// GoogleTokenLogin signs in or registers with a Google token.
// POST /api/auth/google/token
func (h *Handler) GoogleTokenLogin(c *fiber.Ctx) error {
	var req TokenRequest
	if err := c.BodyParser(&req); err != nil || strings.TrimSpace(req.Token) == "" {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}
	info, err := h.verifyGoogleToken(strings.TrimSpace(req.Token))
	if err != nil {
		return utils.Unauthorized(c, "رمز Google غير صالح")
	}
	user, token, err := h.svc.LoginOrRegisterGoogleUser(info, h.registrationAllowed(c))
	return h.finishTokenLogin(c, user, token, err)
}

// FacebookTokenLogin signs in or registers with a Facebook user access token.
// POST /api/auth/facebook/token
func (h *Handler) FacebookTokenLogin(c *fiber.Ctx) error {
	var req TokenRequest
	if err := c.BodyParser(&req); err != nil || strings.TrimSpace(req.Token) == "" {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}
	info, err := h.verifyFacebookToken(strings.TrimSpace(req.Token))
	if err != nil {
		return utils.Unauthorized(c, "رمز Facebook غير صالح")
	}
	user, token, err := h.svc.LoginOrRegisterFacebookUser(info, h.registrationAllowed(c))
	return h.finishTokenLogin(c, user, token, err)
}

func (h *Handler) finishTokenLogin(c *fiber.Ctx, user *models.User, token string, err error) error {
	switch {
	case errors.Is(err, services.ErrRegistrationDisabled):
		return utils.ForbiddenCode(c, "REGISTRATION_DISABLED", err.Error())
	case errors.Is(err, services.ErrOAuthEmailUnverified):
		return utils.ForbiddenCode(c, "OAUTH_EMAIL_REQUIRED", "لم يصلنا بريد إلكتروني مؤكد من حسابك. اسمح بمشاركة البريد أو سجّل بالبريد وكلمة المرور.")
	case err != nil || user == nil:
		return utils.InternalError(c, "تعذر تسجيل الدخول")
	}
	refreshToken, err := h.svc.GenerateRefreshTokenForUser(user.ID, user.Email, token)
	if err != nil {
		return utils.InternalError(c, "تعذر بدء الجلسة")
	}
	h.setAuthCookies(c, token, refreshToken)
	return c.JSON(fiber.Map{
		"success":       true,
		"message":       "تم تسجيل الدخول بنجاح",
		"token":         token,
		"refresh_token": refreshToken,
		"data":          buildUserResponse(user, h.cfg.Storage.URL),
	})
}

// verifyGoogleToken accepts only tokens issued to our own client IDs. Any other
// app the person signed in to holds a valid Google token too, and could
// otherwise use it to enter their account here.
func (h *Handler) verifyGoogleToken(token string) (*services.GoogleUserInfo, error) {
	isIDToken := strings.Count(token, ".") == 2 && !strings.HasPrefix(token, "ya29.")
	parameter := "access_token"
	if isIDToken {
		parameter = "id_token"
	}

	var claims struct {
		Issuer        string `json:"iss"`
		Audience      string `json:"aud"`
		Subject       string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified any    `json:"email_verified"` // Google sends "true"
		Name          string `json:"name"`
		Picture       string `json:"picture"`
	}
	if err := providerGet(googleTokenInfoURL+"?"+url.Values{parameter: {token}}.Encode(), "", &claims); err != nil {
		return nil, err
	}
	if !h.ownGoogleClient(claims.Audience) || claims.Subject == "" {
		return nil, errForeignToken
	}
	if isIDToken {
		if claims.Issuer != "https://accounts.google.com" && claims.Issuer != "accounts.google.com" {
			return nil, errForeignToken
		}
		return &services.GoogleUserInfo{
			ID: claims.Subject, Email: claims.Email, Name: claims.Name, Picture: claims.Picture,
			VerifiedEmail: fmt.Sprint(claims.EmailVerified) == "true",
		}, nil
	}

	// Access tokens carry no name or photo.
	var info services.GoogleUserInfo
	if err := providerGet(googleUserInfoURL, token, &info); err != nil {
		return nil, err
	}
	if info.ID != claims.Subject {
		return nil, errForeignToken
	}
	return &info, nil
}

func (h *Handler) ownGoogleClient(audience string) bool {
	if audience == "" {
		return false
	}
	for _, id := range append([]string{h.cfg.Google.ClientID}, h.cfg.Google.AllowedClientIDs...) {
		if id = strings.TrimSpace(id); id != "" && subtle.ConstantTimeCompare([]byte(id), []byte(audience)) == 1 {
			return true
		}
	}
	return false
}

// verifyFacebookToken applies the same rule through Facebook's debug_token.
func (h *Handler) verifyFacebookToken(token string) (*services.FacebookUserInfo, error) {
	app := h.cfg.Facebook
	if app.AppID == "" || app.AppSecret == "" {
		return nil, errForeignToken
	}
	var debug struct {
		Data struct {
			AppID   string `json:"app_id"`
			IsValid bool   `json:"is_valid"`
			UserID  string `json:"user_id"`
		} `json:"data"`
	}
	query := url.Values{"input_token": {token}, "access_token": {app.AppID + "|" + app.AppSecret}}
	if err := providerGet(facebookGraphURL+"/debug_token?"+query.Encode(), "", &debug); err != nil {
		return nil, err
	}
	if !debug.Data.IsValid || debug.Data.AppID != app.AppID {
		return nil, errForeignToken
	}
	info, err := h.fetchFacebookUserInfo(token)
	if err != nil {
		return nil, err
	}
	if info.ID != debug.Data.UserID {
		return nil, errForeignToken
	}
	return info, nil
}

// providerGet never returns the underlying HTTP error: it contains the URL, and
// with it the token or the app secret, which must not reach the logs.
func providerGet(endpoint, bearer string, target any) error {
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return errProviderReply
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return errProviderReply
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(target) != nil {
		return errProviderReply
	}
	return nil
}
