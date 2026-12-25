package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/mail"
	"regexp"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/repositories"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

// smtpRequest holds SMTP settings sent from the dashboard for on-the-fly testing.
type smtpRequest struct {
	Email       string `json:"email"` // destination address for test email (optional)
	Host        string `json:"host"`
	Port        string `json:"port"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	Encryption  string `json:"encryption"`
	FromAddress string `json:"from_address"`
	FromName    string `json:"from_name"`
}

// mailConfigFromRequest converts the dashboard request body into a MailConfig,
// falling back to the global config for any field that is not provided.
//
// The stored password is only used with the stored server and username. Otherwise
// anyone with "manage settings" could send it to a server of their choice.
func mailConfigFromRequest(stored config.MailConfig, req smtpRequest) (config.MailConfig, error) {
	base := stored
	if req.Host != "" {
		base.Host = req.Host
	}
	if req.Port != "" {
		if p, err := strconv.Atoi(req.Port); err == nil {
			base.Port = p
		}
	}
	if req.Username != "" {
		base.Username = req.Username
	}
	if req.Password != "" && req.Password != settingsSecretMask {
		base.Password = req.Password
	}
	if req.Encryption != "" {
		base.Encryption = req.Encryption
	}
	if req.FromAddress != "" {
		base.FromAddress = req.FromAddress
	}
	if req.FromName != "" {
		base.FromName = req.FromName
	}
	typedPassword := req.Password != "" && req.Password != settingsSecretMask
	if !typedPassword && stored.Password != "" && mailServerChanged(stored, base) {
		return config.MailConfig{}, errMailPasswordRequired
	}
	return base, nil
}

var errMailPasswordRequired = errors.New("عند تغيير خادم البريد أو المنفذ أو اسم المستخدم يجب إدخال كلمة المرور من جديد")

type mailServer struct {
	host, username string
	port           int
}

func (a mailServer) sameAs(b mailServer) bool {
	return strings.EqualFold(strings.TrimSpace(a.host), strings.TrimSpace(b.host)) &&
		a.port == b.port &&
		strings.TrimSpace(a.username) == strings.TrimSpace(b.username)
}

func mailServerChanged(stored, next config.MailConfig) bool {
	return !mailServer{stored.Host, stored.Username, stored.Port}.sameAs(mailServer{next.Host, next.Username, next.Port})
}

// updated returns the server as it would be after saving the prefixed settings.
func (a mailServer) updated(prefix string, updates map[string]string) mailServer {
	if v, ok := updates[prefix+"_host"]; ok {
		a.host = v
	}
	if v, ok := updates[prefix+"_username"]; ok {
		a.username = v
	}
	if v, ok := updates[prefix+"_port"]; ok {
		if port, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			a.port = port
		}
	}
	return a
}

// requireMailPasswordOnServerChange applies the same rule when settings are
// saved, because the next connection would carry the stored password.
func requireMailPasswordOnServerChange(stored config.MailConfig, updates map[string]string) error {
	smtp := mailServer{stored.Host, stored.Username, stored.Port}
	if stored.Password != "" && updates["mail_password"] == "" && !smtp.sameAs(smtp.updated("mail", updates)) {
		return errMailPasswordRequired
	}
	imap := mailServer{stored.Bounce.Host, stored.Bounce.Username, stored.Bounce.Port}
	if stored.Bounce.Password != "" && updates["bounce_imap_password"] == "" && !imap.sameAs(imap.updated("bounce_imap", updates)) {
		return errMailPasswordRequired
	}
	return nil
}

// overlayMailSettings returns the mail settings as the dashboard shows them:
// saved database values first, then the active configuration.
func overlayMailSettings(active config.MailConfig, saved map[string]string) config.MailConfig {
	present := func(prefix string) map[string]string {
		values := map[string]string{}
		for _, field := range []string{"_host", "_username", "_port"} {
			if v := saved[prefix+field]; v != "" {
				values[prefix+field] = v
			}
		}
		return values
	}
	overlay := func(server mailServer, password, prefix string) (mailServer, string) {
		shown := server.updated(prefix, present(prefix))
		if v := saved[prefix+"_password"]; v != "" && (password == "" || !server.sameAs(shown)) {
			password = v
		}
		return shown, password
	}

	smtp, smtpPassword := overlay(mailServer{active.Host, active.Username, active.Port}, active.Password, "mail")
	active.Host, active.Username, active.Port, active.Password = smtp.host, smtp.username, smtp.port, smtpPassword
	bounce := &active.Bounce
	imap, imapPassword := overlay(mailServer{bounce.Host, bounce.Username, bounce.Port}, bounce.Password, "bounce_imap")
	bounce.Host, bounce.Username, bounce.Port, bounce.Password = imap.host, imap.username, imap.port, imapPassword
	return active
}

func (h *Handler) shownMailConfig(c *fiber.Ctx) (config.MailConfig, error) {
	saved, err := h.svc.GetAll(c.Context(), countryIDFromContext(c))
	if err != nil {
		return config.MailConfig{}, err
	}
	return overlayMailSettings(config.Get().Mail, saved), nil
}

// secretSettingKeys are settings whose real value must never round-trip back to the browser in
// GetAll — they're masked there and, on Update, a submitted value equal to settingsSecretMask is
// treated as "left unchanged" and dropped rather than overwriting the real stored secret. Without
// this, any account with the (non-super-admin-only) "manage settings" permission could read live
// mail/OAuth/IMAP credentials in one GET, unnecessarily widening what a compromised
// lower-privileged account or a dashboard XSS could exfiltrate.
var secretSettingKeys = map[string]bool{
	"mail_password":        true,
	"google_client_secret": true,
	"facebook_app_secret":  true,
	"bounce_imap_password": true,
}

const settingsSecretMask = "••••••••"

// maskSecrets replaces the real value of each secretSettingKeys entry with settingsSecretMask
// (or leaves it empty if genuinely unset, so the dashboard still shows "not configured").
func maskSecrets(m map[string]string) {
	for key := range secretSettingKeys {
		if v, ok := m[key]; ok && v != "" {
			m[key] = settingsSecretMask
		}
	}
}

// stripUnchangedSecrets drops any secretSettingKeys entry left as the mask placeholder — the
// dashboard always resubmits the full form, so an admin who didn't touch a password field would
// otherwise overwrite the real secret with the literal mask string.
func stripUnchangedSecrets(updates map[string]string) {
	for key := range secretSettingKeys {
		if updates[key] == settingsSecretMask {
			delete(updates, key)
		}
	}
}

// envKeyMap maps dashboard setting keys to their .env variable names.
var envKeyMap = map[string]string{
	"mail_mailer":          "MAIL_MAILER",
	"mail_host":            "MAIL_HOST",
	"mail_port":            "MAIL_PORT",
	"mail_username":        "MAIL_USERNAME",
	"mail_password":        "MAIL_PASSWORD",
	"mail_encryption":      "MAIL_ENCRYPTION",
	"mail_from_address":    "MAIL_FROM_ADDRESS",
	"mail_from_name":       "MAIL_FROM_NAME",
	"google_client_id":     "GOOGLE_CLIENT_ID",
	"google_client_secret": "GOOGLE_CLIENT_SECRET",
	"google_redirect_uri":  "GOOGLE_REDIRECT_URI",
	// Facebook OAuth
	"facebook_app_id":       "FACEBOOK_APP_ID",
	"facebook_app_secret":   "FACEBOOK_APP_SECRET",
	"facebook_redirect_uri": "FACEBOOK_REDIRECT_URI",
	// Bounce mailbox settings
	"mail_bounce_address":      "MAIL_BOUNCE_ADDRESS",
	"bounce_processor_enabled": "BOUNCE_PROCESSOR_ENABLED",
	"bounce_imap_host":         "BOUNCE_IMAP_HOST",
	"bounce_imap_port":         "BOUNCE_IMAP_PORT",
	"bounce_imap_username":     "BOUNCE_IMAP_USERNAME",
	"bounce_imap_password":     "BOUNCE_IMAP_PASSWORD",
	"bounce_imap_tls":          "BOUNCE_IMAP_TLS",
}

// applyEnvAndConfigUpdates writes changed env-backed settings to .env and syncs in-memory configs.
func applyEnvAndConfigUpdates(updates map[string]string) {
	envUpdates := make(map[string]string)
	for settingKey, envKey := range envKeyMap {
		if v, ok := updates[settingKey]; ok {
			envUpdates[envKey] = v
		}
	}
	if len(envUpdates) == 0 {
		return
	}

	// Update the .env file so the values survive a server restart.
	if err := utils.UpdateEnvFile(".env", envUpdates); err != nil {
		// Non-fatal: in-memory update still applies.
		_ = err
	}

	// Sync in-memory mail config.
	cur := config.Get().Mail
	if v, ok := updates["mail_mailer"]; ok {
		cur.Mailer = v
	}
	if v, ok := updates["mail_host"]; ok {
		cur.Host = v
	}
	if v, ok := updates["mail_port"]; ok {
		if p, err := strconv.Atoi(v); err == nil {
			cur.Port = p
		}
	}
	if v, ok := updates["mail_username"]; ok {
		cur.Username = v
	}
	if v, ok := updates["mail_password"]; ok {
		cur.Password = v
	}
	if v, ok := updates["mail_encryption"]; ok {
		cur.Encryption = v
	}
	if v, ok := updates["mail_from_address"]; ok {
		cur.FromAddress = v
	}
	if v, ok := updates["mail_from_name"]; ok {
		cur.FromName = v
	}
	if v, ok := updates["mail_bounce_address"]; ok {
		cur.BounceAddress = v
		config.UpdateBounceAddress(v)
	}
	config.UpdateMailConfig(cur)

	// Sync in-memory bounce mailbox config.
	bCur := config.Get().Mail.Bounce
	changed := false
	if v, ok := updates["bounce_processor_enabled"]; ok {
		bCur.Enabled = v == "true" || v == "1"
		changed = true
	}
	if v, ok := updates["bounce_imap_host"]; ok {
		bCur.Host = v
		changed = true
	}
	if v, ok := updates["bounce_imap_port"]; ok {
		if p, err := strconv.Atoi(v); err == nil {
			bCur.Port = p
		}
		changed = true
	}
	if v, ok := updates["bounce_imap_username"]; ok {
		bCur.Username = v
		changed = true
	}
	if v, ok := updates["bounce_imap_password"]; ok {
		bCur.Password = v
		changed = true
	}
	if v, ok := updates["bounce_imap_tls"]; ok {
		bCur.TLS = v == "true" || v == "1"
		changed = true
	}
	if changed {
		config.UpdateBounceConfig(bCur)
	}

	// Sync in-memory Google config.
	gCur := config.Get().Google
	if v, ok := updates["google_client_id"]; ok {
		gCur.ClientID = v
	}
	if v, ok := updates["google_client_secret"]; ok {
		gCur.ClientSecret = v
	}
	if v, ok := updates["google_redirect_uri"]; ok {
		gCur.RedirectURI = v
	}
	config.UpdateGoogleConfig(gCur)

	// Sync in-memory Facebook config.
	fCur := config.Get().Facebook
	if v, ok := updates["facebook_app_id"]; ok {
		fCur.AppID = v
	}
	if v, ok := updates["facebook_app_secret"]; ok {
		fCur.AppSecret = v
	}
	if v, ok := updates["facebook_redirect_uri"]; ok {
		fCur.RedirectURI = v
	}
	config.UpdateFacebookConfig(fCur)
}

var gaMeasurementIDRe = regexp.MustCompile(`^G-[A-Za-z0-9]+$`)

// validateSettingFormats rejects a handful of fields that previously saved silently with no
// shape check at all, surfacing only much later as a runtime failure with no link back to the
// bad save: an invalid mail_from_address/mail_bounce_address only failed once a receiving mail
// server rejected it (DMARC/SPF hygiene issue by then), a non-numeric mail_port/bounce_imap_port
// wrote straight to .env and silently became 0 on the next restart (config.Load's v.GetInt
// returns 0 for anything unparseable), a malformed redirect URI only surfaced as Google/
// Facebook's own redirect_uri_mismatch error, and google_analytics_id had no check at all despite
// adsense_client (right next to it in the same form) already being validated.
func validateSettingFormats(updates map[string]string) error {
	for _, key := range []string{"mail_from_address", "mail_bounce_address"} {
		if v := strings.TrimSpace(updates[key]); v != "" {
			if _, err := mail.ParseAddress(v); err != nil {
				return fmt.Errorf("%s: must be a valid email address", key)
			}
		}
	}
	for _, key := range []string{"mail_port", "bounce_imap_port"} {
		if v := strings.TrimSpace(updates[key]); v != "" {
			port, err := strconv.Atoi(v)
			if err != nil || port < 1 || port > 65535 {
				return fmt.Errorf("%s: must be a port number between 1 and 65535", key)
			}
		}
	}
	for _, key := range []string{"google_redirect_uri", "facebook_redirect_uri"} {
		if v := strings.TrimSpace(updates[key]); v != "" {
			parsed, err := url.ParseRequestURI(v)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				return fmt.Errorf("%s: must be a valid http(s) URL", key)
			}
		}
	}
	if v := strings.TrimSpace(updates["google_analytics_id"]); v != "" && !gaMeasurementIDRe.MatchString(v) {
		return fmt.Errorf("google_analytics_id: invalid format, expected G-XXXXXXXXXX")
	}
	return nil
}

var (
	adsenseClientRe   = regexp.MustCompile(`^ca-pub-\d+$`)
	adSlotRe          = regexp.MustCompile(`^\d+$`)
	adFormatRe        = regexp.MustCompile(`^[A-Za-z0-9_, -]+$`)
	adLayoutRe        = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	adLayoutKeyRe     = regexp.MustCompile(`^[A-Za-z0-9_+\-]+$`)
	adMatchedLayoutRe = regexp.MustCompile(`^[A-Za-z0-9_, -]+$`)
	adMatchedGridRe   = regexp.MustCompile(`^[0-9, ]+$`)
	adAllowedKeys     = map[string]bool{
		"ad_slot": true, "format": true, "responsive": true, "ad_layout": true, "ad_layout_key": true, "ad_type": true,
		"matched_content_ui_type": true, "matched_content_rows_num": true, "matched_content_columns_num": true,
	}
	adForbiddenWords = []string{"<script", "<iframe", "javascript:", "data:", "vbscript:"}
)

// validateAdUpdates rejects any google_ads_* value that is not empty or a safe
// JSON object containing a supported Display, In-Article, or Multiplex ad config.
// validateNoControlChars rejects CR/LF/NUL in env-backed setting values (envKeyMap keys only).
// Without this, a value for one of those keys that embeds "\n" survives straight through
// UpdateEnvFile — which only quotes values containing a space/tab, so a value with no spaces
// (e.g. "x\nJWT_SECRET=<attacker-chosen-32-byte-string>") is written to .env completely
// unquoted and becomes its own real line. gotenv (the parser config.Load uses for .env) then
// reads that as a second, independent KEY=VALUE assignment that takes effect on the next
// restart — letting anyone holding "manage settings" (not necessarily a super-admin) plant an
// arbitrary env var, up to and including overwriting JWT_SECRET to forge tokens for any
// account. None of the env-backed settings (hosts, ports, credentials) have any legitimate
// reason to contain a newline, so those specifically are rejected outright rather than
// silently stripped.
//
// Scoped to envKeyMap only — NOT every setting: robots_txt, footer_text, meta_description, and
// the rss_*_content templates are DB-only (never touch UpdateEnvFile) and are only meaningful
// as multi-line text (a real robots.txt is nothing but newline-separated directives). An
// earlier version of this check ran over every key in the payload, which meant saving any of
// those fields tripped this validation and rejected the *entire* settings form in one request
// (this form submits all tabs together) — silently blocking every other change bundled in the
// same save, including on tabs that had nothing to do with the field that failed.
func validateNoControlChars(updates map[string]string) error {
	for key, value := range updates {
		if _, envBacked := envKeyMap[key]; !envBacked {
			continue
		}
		if strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("%s: value must not contain line breaks or control characters", key)
		}
	}
	return nil
}

func validateAdUpdates(updates map[string]string) error {
	for key, value := range updates {
		if key == "adsense_client" {
			if value != "" && !adsenseClientRe.MatchString(strings.TrimSpace(value)) {
				return fmt.Errorf("adsense_client: invalid format, expected ca-pub-XXXXXXXXXX")
			}
			continue
		}
		if !strings.HasPrefix(key, "google_ads_") {
			continue
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		lower := strings.ToLower(value)
		for _, forbidden := range adForbiddenWords {
			if strings.Contains(lower, forbidden) {
				return fmt.Errorf("%s: forbidden content", key)
			}
		}
		var parsed map[string]interface{}
		if err := json.Unmarshal([]byte(value), &parsed); err != nil {
			return fmt.Errorf("%s: must be empty or a JSON object {ad_slot, format, responsive}", key)
		}
		for k := range parsed {
			if !adAllowedKeys[k] {
				return fmt.Errorf("%s: unknown field '%s'", key, k)
			}
		}
		slot, ok := parsed["ad_slot"].(string)
		if !ok || !adSlotRe.MatchString(strings.TrimSpace(slot)) {
			return fmt.Errorf("%s: ad_slot must be a numeric string", key)
		}
		if value, ok := parsed["format"].(string); ok && strings.TrimSpace(value) != "" && !adFormatRe.MatchString(strings.TrimSpace(value)) {
			return fmt.Errorf("%s: format must be a safe string", key)
		}
		if value, ok := parsed["ad_layout"].(string); ok && strings.TrimSpace(value) != "" && !adLayoutRe.MatchString(strings.TrimSpace(value)) {
			return fmt.Errorf("%s: ad_layout must be a safe string", key)
		}
		if value, ok := parsed["ad_layout_key"].(string); ok && strings.TrimSpace(value) != "" && !adLayoutKeyRe.MatchString(strings.TrimSpace(value)) {
			return fmt.Errorf("%s: ad_layout_key must be a safe string", key)
		}
		if value, ok := parsed["matched_content_ui_type"].(string); ok && strings.TrimSpace(value) != "" && !adMatchedLayoutRe.MatchString(strings.TrimSpace(value)) {
			return fmt.Errorf("%s: matched_content_ui_type must be a safe string", key)
		}
		if value, ok := parsed["matched_content_rows_num"].(string); ok && strings.TrimSpace(value) != "" && !adMatchedGridRe.MatchString(strings.TrimSpace(value)) {
			return fmt.Errorf("%s: matched_content_rows_num must be a safe string", key)
		}
		if value, ok := parsed["matched_content_columns_num"].(string); ok && strings.TrimSpace(value) != "" && !adMatchedGridRe.MatchString(strings.TrimSpace(value)) {
			return fmt.Errorf("%s: matched_content_columns_num must be a safe string", key)
		}
		if adType, ok := parsed["ad_type"].(string); ok && adType != "" && adType != "display" && adType != "in_article" && adType != "multiplex" {
			return fmt.Errorf("%s: ad_type must be display, in_article, or multiplex", key)
		}
	}
	return nil
}

// Handler contains settings route handlers
type Handler struct {
	svc          services.SettingService
	notification services.NotificationService
}

// New creates a new settings Handler
func New(svc services.SettingService, notification ...services.NotificationService) *Handler {
	h := &Handler{svc: svc}
	if len(notification) > 0 {
		h.notification = notification[0]
	}
	return h
}

func countryIDFromContext(c *fiber.Ctx) database.CountryID {
	if countryID, ok := c.Locals("country_id").(database.CountryID); ok && countryID != 0 {
		return countryID
	}
	return database.CountryJordan
}

// GetAll returns all settings as a flat key→value map for the dashboard.
// @Summary Get Dashboard Settings
// @Description Returns all system settings as a key-value map for the admin dashboard
// @Tags Settings
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param X-Country-Id header string false "Country ID"
// @Success 200 {object} utils.APIResponse{data=map[string]string}
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/settings [get]
func (h *Handler) GetAll(c *fiber.Ctx) error {
	m, err := h.svc.GetAll(c.Context(), countryIDFromContext(c))
	if err != nil {
		return utils.InternalError(c)
	}
	// Populate mail settings from the current in-memory config for any key missing in DB.
	// This ensures the settings page always displays the actual active values, even before
	// the admin has saved them through the dashboard for the first time.
	mailCfg := config.Get().Mail
	googleCfg := config.Get().Google
	facebookCfg := config.Get().Facebook
	bounceCfg := mailCfg.Bounce
	bounceEnabled := "false"
	if bounceCfg.Enabled {
		bounceEnabled = "true"
	}
	bounceTLS := "true"
	if !bounceCfg.TLS {
		bounceTLS = "false"
	}
	envDefaults := map[string]string{
		"mail_host":            mailCfg.Host,
		"mail_port":            strconv.Itoa(mailCfg.Port),
		"mail_username":        mailCfg.Username,
		"mail_password":        mailCfg.Password,
		"mail_encryption":      mailCfg.Encryption,
		"mail_from_address":    mailCfg.FromAddress,
		"mail_from_name":       mailCfg.FromName,
		"google_client_id":     googleCfg.ClientID,
		"google_client_secret": googleCfg.ClientSecret,
		"google_redirect_uri":  googleCfg.RedirectURI,
		// Facebook OAuth
		"facebook_app_id":       facebookCfg.AppID,
		"facebook_app_secret":   facebookCfg.AppSecret,
		"facebook_redirect_uri": facebookCfg.RedirectURI,
		// Bounce mailbox
		"mail_bounce_address":      mailCfg.BounceAddress,
		"bounce_processor_enabled": bounceEnabled,
		"bounce_imap_host":         bounceCfg.Host,
		"bounce_imap_port":         strconv.Itoa(bounceCfg.Port),
		"bounce_imap_username":     bounceCfg.Username,
		"bounce_imap_password":     bounceCfg.Password,
		"bounce_imap_tls":          bounceTLS,
	}
	for k, v := range envDefaults {
		if existing, ok := m[k]; !ok || existing == "" {
			m[k] = v
		}
	}
	// Download-gate defaults. The key is DB-only (not env-backed) so a brand-new
	// install still shows "require login" as the current behavior.
	if _, ok := m["require_login_for_download"]; !ok {
		m["require_login_for_download"] = "true"
	}
	maskSecrets(m)
	return utils.Success(c, "success", m)
}

// allowedSettingImageKeys lists the setting keys that accept file uploads.
var allowedSettingImageKeys = map[string]bool{
	"site_logo":     true,
	"site_favicon":  true,
	"site_og_image": true,
}

// Update saves settings using a batch upsert (INSERT … ON DUPLICATE KEY UPDATE).
// Accepts both application/json (key/value map) and multipart/form-data (for image uploads).
// @Summary Update Settings
// @Description Update system settings. Supports both JSON and Multipart Form Data for logo/favicon uploads.
// @Tags Settings
// @Accept json
// @Accept mpfd
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param X-Country-Id header string false "Country ID"
// @Param settings body map[string]string false "Settings key-value pairs (if JSON)"
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Router /dashboard/settings [post]
func (h *Handler) Update(c *fiber.Ctx) error {
	updates := make(map[string]string)

	ct := string(c.Request().Header.ContentType())
	if strings.Contains(ct, "multipart/form-data") {
		// Parse multipart: handle text fields and image file fields
		form, err := c.MultipartForm()
		if err != nil {
			return utils.BadRequest(c, "بيانات غير صحيحة")
		}
		for key, vals := range form.Value {
			if len(vals) > 0 {
				updates[key] = vals[0]
			}
		}
		fileRepo := repositories.NewFileRepository()
		fileSvc := services.NewFileService(fileRepo)
		for key, files := range form.File {
			if !allowedSettingImageKeys[key] || len(files) == 0 {
				continue
			}
			if uploaded, err := fileSvc.UploadImage(files[0], "settings"); err == nil {
				updates[key] = uploaded.Path
			}
		}
	} else {
		var body map[string]string
		if err := c.BodyParser(&body); err != nil {
			return utils.BadRequest(c, "بيانات غير صحيحة")
		}
		updates = body
	}

	if len(updates) == 0 {
		return utils.BadRequest(c, "لا توجد بيانات للحفظ")
	}

	stripUnchangedSecrets(updates)

	stored, err := h.shownMailConfig(c)
	if err != nil {
		return utils.InternalError(c, "تعذّر قراءة الإعدادات الحالية")
	}
	if err := requireMailPasswordOnServerChange(stored, updates); err != nil {
		return utils.BadRequest(c, err.Error())
	}

	if err := validateNoControlChars(updates); err != nil {
		return utils.BadRequest(c, err.Error())
	}

	if err := validateAdUpdates(updates); err != nil {
		return utils.BadRequest(c, err.Error())
	}

	if err := validateSettingFormats(updates); err != nil {
		return utils.BadRequest(c, err.Error())
	}

	var userID uint
	if user, ok := c.Locals("user").(*models.User); ok && user != nil {
		userID = user.ID
	}

	if err := h.svc.Update(c.Context(), countryIDFromContext(c), updates, userID); err != nil {
		return utils.InternalError(c, "فشل حفظ الإعدادات")
	}

	// Persist env-backed settings to .env and sync in-memory configs immediately.
	applyEnvAndConfigUpdates(updates)

	// If any globally-consistent setting is updated, invalidate the settings
	// cache for ALL country databases so the new value is reflected everywhere.
	globalKeys := []string{"adsense_client", "canonical_url", "site_url", "site_name", "contact_email", "recaptcha_site_key"}
	for _, gk := range globalKeys {
		if _, ok := updates[gk]; ok {
			invalidateAllCountrySettingsCache()
			break
		}
	}

	return utils.Success(c, "تم حفظ الإعدادات بنجاح", updates)
}

// TestSMTP tests the SMTP connection
// @Summary Test SMTP Connection
// @Description Tests the configured SMTP server connection
// @Tags Settings
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Router /dashboard/settings/smtp/test [post]
func (h *Handler) TestSMTP(c *fiber.Ctx) error {
	var req smtpRequest
	_ = c.BodyParser(&req)
	stored, err := h.shownMailConfig(c)
	if err != nil {
		return utils.InternalError(c)
	}
	mailCfg, err := mailConfigFromRequest(stored, req)
	if err != nil {
		return utils.BadRequest(c, err.Error())
	}
	mailSvc := services.NewMailServiceWithConfig(mailCfg)
	if err := mailSvc.TestSMTP(); err != nil {
		return utils.BadRequest(c, "فشل الاتصال بخادم البريد: "+err.Error())
	}
	return utils.Success(c, "تم الاتصال بخادم البريد بنجاح", nil)
}

// SendTestEmail sends a test email to the current user
// @Summary Send Test Email
// @Description Sends a test email via SMTP to the authenticated user's email address
// @Tags Settings
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Success 200 {object} utils.APIResponse
// @Failure 401 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Router /dashboard/settings/smtp/send-test [post]
func (h *Handler) SendTestEmail(c *fiber.Ctx) error {
	user, _ := c.Locals("user").(*models.User)
	if user == nil {
		return utils.Unauthorized(c)
	}

	var req smtpRequest
	_ = c.BodyParser(&req)
	toEmail := user.Email
	if req.Email != "" {
		toEmail = req.Email
	}
	stored, err := h.shownMailConfig(c)
	if err != nil {
		return utils.InternalError(c)
	}
	mailCfg, err := mailConfigFromRequest(stored, req)
	if err != nil {
		return utils.BadRequest(c, err.Error())
	}
	mailSvc := services.NewMailServiceWithConfig(mailCfg)
	if err := mailSvc.Send(toEmail, "رسالة اختبار - Imanjo",
		"<p>هذه رسالة اختبار لإعدادات البريد الإلكتروني.</p>", true); err != nil {
		return utils.BadRequest(c, "فشل إرسال البريد: "+err.Error())
	}

	return utils.Success(c, "تم إرسال رسالة الاختبار بنجاح", nil)
}

// RobotsRequest represents the robots.txt update payload
type RobotsRequest struct {
	Content string `json:"content" validate:"required"`
}

// UpdateRobots updates the robots.txt content
// @Summary Update robots.txt
// @Description Updates the site's robots.txt content
// @Tags Settings
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param X-Country-Id header string false "Country ID"
// @Param body body RobotsRequest true "robots.txt content"
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Router /dashboard/settings/robots [post]
func (h *Handler) UpdateRobots(c *fiber.Ctx) error {
	var req RobotsRequest
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}

	var userID uint
	if user, ok := c.Locals("user").(*models.User); ok && user != nil {
		userID = user.ID
	}

	if err := h.svc.Update(c.Context(), countryIDFromContext(c), map[string]string{"robots_txt": req.Content}, userID); err != nil {
		return utils.InternalError(c, "فشل تحديث ملف robots.txt")
	}

	return utils.Success(c, "تم تحديث ملف robots.txt بنجاح", nil)
}

// GetPublic returns public-facing settings.
// Result is cached in Redis for settingsCacheTTL to avoid a full table scan on every request.
// @Summary Get Public Settings
// @Description Returns public-facing settings required by the frontend application
// @Tags Public
// @Produce json
// @Param X-Country-Id header string false "Country ID"
// @Success 200 {object} utils.APIResponse{data=map[string]string}
// @Router /front/settings [get]
func (h *Handler) GetPublic(c *fiber.Ctx) error {
	result, err := h.svc.GetPublic(c.Context(), countryIDFromContext(c))
	if err != nil {
		return utils.InternalError(c)
	}
	return utils.Success(c, "success", result)
}

// IMANJO_RECAPTCHA_SERVER_VERIFY_V2
// verifyRecaptchaResponse validates a reCAPTCHA token with Google.
// The Secret Key is backend-only and is never exposed to the browser.
func verifyRecaptchaResponse(token, secret string) (bool, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return false, fmt.Errorf("recaptcha secret key is not configured")
	}

	token = strings.TrimSpace(token)
	if token == "" {
		return false, nil
	}

	form := url.Values{}
	form.Set("secret", secret)
	form.Set("response", token)

	client := &http.Client{
		Timeout: 8 * time.Second,
	}

	resp, err := client.PostForm(
		"https://www.google.com/recaptcha/api/siteverify",
		form,
	)
	if err != nil {
		return false, fmt.Errorf(
			"recaptcha siteverify request failed: %w",
			err,
		)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf(
			"recaptcha siteverify returned HTTP %d",
			resp.StatusCode,
		)
	}

	var result struct {
		Success    bool     `json:"success"`
		Hostname   string   `json:"hostname"`
		ErrorCodes []string `json:"error-codes"`
	}

	decoder := json.NewDecoder(
		io.LimitReader(resp.Body, 64<<10),
	)

	if err := decoder.Decode(&result); err != nil {
		return false, fmt.Errorf(
			"invalid recaptcha siteverify response: %w",
			err,
		)
	}

	if !result.Success {
		return false, nil
	}

	// ImanJo uses the canonical apex domain.
	if !strings.EqualFold(
		strings.TrimSpace(result.Hostname),
		"imanjo.com",
	) {
		return false, nil
	}

	return true, nil
}

// ContactRequest represents the contact form data
type ContactRequest struct {
	Name      string `json:"name"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
	Subject   string `json:"subject"`
	Message   string `json:"message"`
	Recaptcha string `json:"g-recaptcha-response"`
	PageURL   string `json:"page_url"`
	FormTime  int64  `json:"form_time_ms"`
}

// Contact accepts public contact form submissions.
// @Summary Submit Contact Form
// @Description Accepts public contact form submissions and sends an email to the site administrator
// @Tags Public
// @Accept json
// @Produce json
// @Param X-Country-Id header string false "Country ID"
// @Param request body ContactRequest true "Contact form data"
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /front/contact [post]
func (h *Handler) Contact(c *fiber.Ctx) error {
	var req ContactRequest
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "invalid contact payload")
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Email = strings.TrimSpace(req.Email)
	req.Phone = strings.TrimSpace(req.Phone)
	req.Subject = strings.TrimSpace(req.Subject)
	req.Message = strings.TrimSpace(req.Message)
	req.Recaptcha = strings.TrimSpace(req.Recaptcha)
	req.PageURL = strings.TrimSpace(req.PageURL)

	if req.Name == "" || req.Email == "" || req.Subject == "" || req.Message == "" {
		return utils.BadRequest(c, "name, email, subject and message are required")
	}
	if _, err := mail.ParseAddress(req.Email); err != nil {
		return utils.BadRequest(c, "invalid email address")
	}
	if req.FormTime > 0 && req.FormTime < 1200 {
		return utils.BadRequest(c, "contact form submitted too quickly")
	}

	settings, _ := h.svc.GetPublic(c.Context(), countryIDFromContext(c))
	// reCAPTCHA is only enforced when a site key is configured in settings.
	// Without a configured key the widget is not shown, so the token will be empty.
	if settings["recaptcha_site_key"] != "" {
		if req.Recaptcha == "" {
			return utils.BadRequest(c, "recaptcha token is required")
		}

		// recaptcha_secret_key is private (excluded from GetPublic by the "secret" marker in
		// isPublicSettingKey), so it has to come from the admin-only settings map, not the
		// public one above. Previously this read a raw RECAPTCHA_SECRET_KEY env var that the
		// dashboard's "المفتاح السري" field never actually wrote to — an admin who configured
		// both reCAPTCHA fields entirely through the dashboard (the only place the UI offers)
		// got a site key that rendered the widget and a secret key that silently did nothing,
		// so every contact-form submission failed once reCAPTCHA was turned on. The env var is
		// kept as a fallback for any existing deployment that already set it that way.
		allSettings, _ := h.svc.GetAll(c.Context(), countryIDFromContext(c))
		secret := strings.TrimSpace(allSettings["recaptcha_secret_key"])
		if secret == "" {
			secret = os.Getenv("RECAPTCHA_SECRET_KEY")
		}

		verified, verifyErr := verifyRecaptchaResponse(req.Recaptcha, secret)
		if verifyErr != nil {
			return utils.InternalError(c, "تعذر التحقق من reCAPTCHA")
		}

		if !verified {
			return utils.BadRequest(c, "فشل التحقق من reCAPTCHA")
		}
	}
	recipient := firstSetting(settings, "contact_email", "site_email")
	if recipient == "" {
		recipient = config.Get().Mail.FromAddress
	}
	if recipient == "" {
		return utils.BadRequest(c, "contact email is not configured")
	}

	body := fmt.Sprintf(`
<div dir="rtl" style="font-family: Arial, sans-serif; line-height: 1.8">
  <h2>Contact form message</h2>
  <p><strong>Name:</strong> %s</p>
  <p><strong>Email:</strong> %s</p>
  <p><strong>Phone:</strong> %s</p>
  <p><strong>Page:</strong> %s</p>
  <hr>
  <p>%s</p>
</div>`,
		html.EscapeString(req.Name),
		html.EscapeString(req.Email),
		html.EscapeString(req.Phone),
		html.EscapeString(req.PageURL),
		html.EscapeString(req.Message),
	)

	subject := "Contact form: " + req.Subject
	if err := services.NewMailService().Send(recipient, subject, body, true); err != nil {
		return utils.InternalError(c, "failed to send contact message")
	}

	// Persist to DB so the dashboard inbox can display it
	contactMsg := &models.ContactMessage{
		Name:    req.Name,
		Email:   req.Email,
		Phone:   req.Phone,
		Subject: req.Subject,
		Message: req.Message,
		PageURL: req.PageURL,
	}
	_ = repositories.NewContactMessageRepository().Create(contactMsg)

	if h.notification != nil {
		go func() {
			_ = h.notification.NotifyUsersWithPermissions(
				"App\\Notifications\\ContactMessageReceived",
				"رسالة تواصل جديدة",
				fmt.Sprintf("رسالة جديدة من %s: %s", req.Name, req.Subject),
				"/dashboard/messages?tab=contact",
				[]string{"manage messages", "manage notifications"},
			)
		}()
	}

	return utils.Success(c, "contact message sent successfully", nil)
}

func firstSetting(settings map[string]string, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(settings[key]); value != "" {
			return value
		}
	}
	return ""
}

// invalidateAllCountrySettingsCache clears the Redis settings cache for every
// country database. Call this whenever a setting that must be globally consistent
// (e.g. adsense_client) is updated from the dashboard.
func invalidateAllCountrySettingsCache() {
	countryCodes := []string{"jo", "sa", "eg", "ps"}
	for _, code := range countryCodes {
		services.InvalidateCache(database.Redis().Key("settings", code))
	}
}
