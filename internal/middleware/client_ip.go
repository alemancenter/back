package middleware

import (
	"crypto/subtle"
	"net"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/utils"
)

// CanonicalClientIP keeps the visitor's address when Astro reaches the API
// through the public API host. Nginx then sets X-Real-IP to the web server's
// own address, so without this every visitor would share one IP and one login
// limit. It must run before any middleware that reads the client IP.
func CanonicalClientIP() fiber.Handler {
	return canonicalClientIP(config.Get())
}

func canonicalClientIP(cfg *config.Config) fiber.Handler {
	return func(c *fiber.Ctx) error {
		realIP := strings.TrimSpace(c.Get("X-Real-IP"))
		// Both conditions are required. The key alone must not let a caller
		// choose its own address.
		if realIP != "" && validFrontendKey(cfg, c.Get("X-Frontend-Key")) && isTrustedServerIP(cfg, realIP) {
			if visitor := utils.FirstForwardedIP(c.Get("X-Forwarded-For")); visitor != "" {
				c.Request().Header.Set("X-Real-IP", visitor)
			}
		}
		return c.Next()
	}
}

func validFrontendKey(cfg *config.Config, key string) bool {
	return cfg.Frontend.APIKey != "" &&
		subtle.ConstantTimeCompare([]byte(key), []byte(cfg.Frontend.APIKey)) == 1
}

// isTrustedServerIP reports whether ip is loopback or one of our own servers.
func isTrustedServerIP(cfg *config.Config, ip string) bool {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return false
	}
	if parsed.IsLoopback() {
		return true
	}
	for _, list := range [][]string{cfg.App.TrustedProxies, cfg.Frontend.SSRTrustedIPs} {
		for _, entry := range list {
			if trusted := net.ParseIP(strings.TrimSpace(entry)); trusted != nil && trusted.Equal(parsed) {
				return true
			}
		}
	}
	return false
}
