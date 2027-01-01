// Package mobile serves the phone app under /api/mobile/v1.
//
// The app cannot hold FRONTEND_API_KEY: anything shipped inside it can be read
// out of the package. So this surface is public by design and stays safe by
// being small. Every reply is built from the types in dto.go, which have no
// field for an email, a phone number or a provider ID of another person.
package mobile

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/repositories"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
	"github.com/imanjo/fiber-api/pkg/logger"
	"go.uber.org/zap"
)

// Prefix is where the app's API lives.
const Prefix = "/api/mobile/v1"

type Handler struct {
	auth     services.AuthService
	users    repositories.UserRepository
	jwt      *services.JWTService
	mail     *services.MailService
	settings services.SettingService
	files    *services.FileService
	teachers services.TeacherSubscriptionService
	cfg      *config.Config
}

func New(auth services.AuthService, users repositories.UserRepository, jwt *services.JWTService,
	mail *services.MailService, settings services.SettingService, files *services.FileService, teachers services.TeacherSubscriptionService) *Handler {
	return &Handler{auth: auth, users: users, jwt: jwt, mail: mail, settings: settings, files: files, teachers: teachers, cfg: config.Get()}
}

var installationPattern = regexp.MustCompile(`^[A-Za-z0-9-]{16,64}$`)

// countHit increments a counter. It is a variable so tests can run without Redis.
var countHit = func(key string, window time.Duration) (int64, error) {
	rdb := database.GetRedis()
	ctx := context.Background()
	full := rdb.Key("mobile_rl", key)
	n, err := rdb.IncrBy(ctx, full, 1)
	if err == nil && n == 1 {
		_ = rdb.Expire(ctx, full, window)
	}
	return n, err
}

const (
	readsPerInstallation = 240
	// Mobile carriers put thousands of phones behind one address, so the limit
	// per address is only a ceiling against scraping, never the main limit.
	readsPerAddress = 6000
)

// Gateway checks the app headers, selects the country and applies the limits.
func Gateway() fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "private, no-store")
		installation := c.Get("X-Installation-Id")
		if !installationPattern.MatchString(installation) {
			return utils.BadRequest(c, "طلب غير مكتمل من التطبيق")
		}
		c.Locals("installation", installation)

		var country database.CountryID
		switch c.Get("X-Country-Id") {
		case "1", "2", "3", "4":
			country = database.CountryIDFromHeader(c.Get("X-Country-Id"))
		default:
			return utils.BadRequest(c, "الدولة غير محددة")
		}
		c.Locals("country_id", country)
		c.Locals("country_code", database.CountryCode(country))

		ip := utils.GetClientIP(c)
		if limited("i:"+installation, readsPerInstallation, time.Minute, false) || limited("a:"+ip, readsPerAddress, time.Minute, false) {
			c.Set("Retry-After", "60")
			return utils.TooManyRequests(c)
		}
		return c.Next()
	}
}

// limited reports whether key passed max. Sign-in paths fail closed when Redis
// is down; reading does not, or a Redis outage would empty the whole app.
func limited(key string, max int64, window time.Duration, failClosed bool) bool {
	n, err := countHit(key, window)
	if err != nil {
		logger.Error("mobile rate limit unavailable", zap.Error(err))
		return failClosed
	}
	return n > max
}

// An installation id is chosen by the caller, so the address is what holds back
// mass sign-ups, mail to strangers and password spraying. The ceilings leave
// room for the many phones behind one carrier address.
var signInPerAddress = map[string]int64{"register": 30, "forgot": 30, "login": 100}

// signInLimit guards endpoints that take or send a secret. subject is the email
// or user the request is about.
func signInLimit(c *fiber.Ctx, name, subject string, perSubject int64, window time.Duration) bool {
	installation, _ := c.Locals("installation").(string)
	perAddress, ok := signInPerAddress[name]
	if !ok {
		perAddress = 300
	}
	if limited(name+":i:"+installation, 20, window, true) || limited(name+":a:"+utils.GetClientIP(c), perAddress, window, true) {
		return true
	}
	return subject != "" && limited(name+":s:"+hash(strings.ToLower(subject)), perSubject, window, true)
}

func tooMany(c *fiber.Ctx, window time.Duration) error {
	c.Set("Retry-After", fmt.Sprint(int(window.Seconds())))
	return utils.TooManyRequests(c)
}

func country(c *fiber.Ctx) database.CountryID {
	id, _ := c.Locals("country_id").(database.CountryID)
	return id
}

// DevTools enables the local sign-in page. It needs an explicit switch and can
// never be on in production.
func DevTools(cfg *config.Config) bool {
	return !cfg.App.IsProduction() && !strings.HasPrefix(strings.ToLower(cfg.App.URL), "https://") &&
		os.Getenv("MOBILE_DEV_LOGIN") == "true"
}

func off(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "false", "0", "no", "off":
		return true
	}
	return false
}

func on(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}

// Config tells the app what is available before it shows anything.
func (h *Handler) Config(c *fiber.Ctx) error {
	settings, err := h.settings.GetPublic(c.Context(), country(c))
	if err != nil {
		settings = map[string]string{}
	}
	countries := []fiber.Map{}
	for _, item := range []struct {
		id         database.CountryID
		name, flag string
	}{{1, "الأردن", "🇯🇴"}, {2, "السعودية", "🇸🇦"}, {3, "مصر", "🇪🇬"}, {4, "فلسطين", "🇵🇸"}} {
		countries = append(countries, fiber.Map{"id": item.id, "code": database.CountryCode(item.id), "name": item.name,
			"flag": item.flag, "available": database.DBForCountry(item.id).Error == nil})
	}
	dev := DevTools(h.cfg)
	site := strings.TrimRight(h.cfg.Frontend.URL, "/")
	return utils.Success(c, "success", fiber.Map{
		"min_version":  envOr("MOBILE_MIN_VERSION", "1.0.0"),
		"maintenance":  on(settings["maintenance_mode"]),
		"registration": !off(settings["enable_registration"]),
		"ads":          !off(os.Getenv("MOBILE_ADS_ENABLED")),
		"countries":    countries,
		"login": fiber.Map{
			"google":   dev || h.cfg.Google.ClientID != "",
			"facebook": dev || h.cfg.Facebook.AppID != "",
		},
		"links": fiber.Map{
			"privacy": site + "/privacy-policy", "terms": site + "/terms-of-service", "contact": site + "/contact-us",
		},
	})
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
