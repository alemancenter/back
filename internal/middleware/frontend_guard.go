package middleware

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/utils"
	"github.com/imanjo/fiber-api/pkg/logger"
	"github.com/gofiber/fiber/v2"
	"go.uber.org/zap"
)

// FrontendGuard validates API requests are from authorized frontends.
// Mirrors Laravel's FrontendApiGuard middleware.
func FrontendGuard() fiber.Handler {
	cfg := config.Get()
	return frontendGuard(cfg)
}

func frontendGuard(cfg *config.Config) fiber.Handler {
	return frontendGuardWith(cfg, newMobileVerifier(cfg))
}

func frontendGuardWith(cfg *config.Config, mobile tokenVerifier) fiber.Handler {
	// Paths excluded from frontend guard validation.
	// OAuth redirect/callback URLs come from external providers (Google, Facebook)
	// without X-Frontend-Key or controlled Origin headers — they must bypass the guard.
	// Email verification links are opened directly from email clients.
	excludedPaths := []string{
		"/api/auth/google/redirect",
		"/api/auth/google/callback",
		"/api/auth/facebook/redirect",
		"/api/auth/facebook/callback",
		"/api/auth/email/verify/",
	}

	return func(c *fiber.Ctx) error {
		path := c.Path()

		// Skip excluded paths
		for _, excluded := range excludedPaths {
			if strings.HasPrefix(path, excluded) {
				return continueWithCountry(c, cfg)
			}
		}

		clientIP := utils.GetClientIP(c)
		origin := c.Get("Origin")
		frontendKey := c.Get("X-Frontend-Key")
		userAgent := c.Get("User-Agent")
		requestedWith := c.Get("X-Requested-With")
		referer := c.Get("Referer")
		authToken := authTokenFromRequest(c)
		isPublicAPIHost := isConfiguredAPIHost(c, cfg)

		// 0. Frontend API key — highest priority, always checked first.
		// Next.js must send: headers: { "X-Frontend-Key": NEXT_PUBLIC_FRONTEND_API_KEY }
		// This bypasses Origin/Referer checks for SSR and curl requests.
		if validFrontendKey(cfg, frontendKey) {
			c.Locals("client_type", "frontend_marker")
			return continueWithCountry(c, cfg)
		}

		// 1. Direct localhost bypass for server-side checks only. A request
		// forwarded by nginx from the public internet is not treated as local,
		// even though c.IP() can be 127.0.0.1 after proxying.
		if isDirectLocalEndpointRequest(c) {
			c.Locals("client_type", "localhost")
			logger.Debug("[FG] tier-1 localhost bypass",
				zap.String("path", path),
				zap.String("ip", clientIP),
				zap.String("real_ip", c.IP()),
			)
			return continueWithCountry(c, cfg)
		}

		// The mobile app calls the API host directly, on its own routes only.
		switch checkMobile(c, cfg, mobile) {
		case mobileAllowed:
			c.Locals("client_type", clientTypeMobile)
			return continueWithCountry(c, cfg)
		case mobileRejected:
			// Not a 404: the app would read that as "content deleted".
			return utils.ForbiddenCode(c, "APP_CHECK_FAILED", "تعذّر التحقق من التطبيق")
		}

		// 2. The public api.imanjo.com host is not a public data surface.
		// Browser traffic must go through imanjo.com's Node proxy, which
		// injects X-Frontend-Key server-side. This blocks direct curl/Postman and
		// direct browser calls to /api/* before public handlers can disclose data.
		if cfg.App.IsProduction() && isPublicAPIHost {
			logger.Warn("[FG] direct public API host blocked",
				zap.String("path", path),
				zap.String("ip", clientIP),
				zap.String("host", c.Hostname()),
				zap.String("origin", origin),
				zap.Bool("has_auth_header", authToken != ""),
			)
			return utils.NotFound(c)
		}
		logger.Debug("[FG] tier-1 NOT localhost",
			zap.String("path", path),
			zap.String("ip", clientIP),
		)

		// 3. SSR (Server-Side Rendering) detection — Node.js/Next.js
		if utils.IsSSRUserAgent(userAgent) {
			isSSRTrusted := false
			if isDirectLocalEndpointRequest(c) {
				isSSRTrusted = true
			} else {
				for _, ip := range cfg.Frontend.SSRTrustedIPs {
					if strings.TrimSpace(ip) == clientIP {
						isSSRTrusted = true
						break
					}
				}
			}
			if isSSRTrusted {
				c.Locals("client_type", "ssr")
				c.Locals("rate_limit_max", cfg.Frontend.SSRRateLimitMax)
				logger.Debug("[FG] tier-2 SSR bypass",
					zap.String("path", path),
					zap.String("ip", clientIP),
				)
				return continueWithCountry(c, cfg)
			}
			logger.Debug("[FG] tier-2 SSR blocked",
				zap.String("path", path),
				zap.String("ip", clientIP),
			)
		}

		// 4. Authenticated token: Authorization bearer or transitional HttpOnly cookie
		if authToken != "" {
			c.Locals("client_type", "auth_token")
			return continueWithCountry(c, cfg)
		}

		// 5. Origin + Referer validation (browser CORS)
		if origin != "" {
			if isAllowedOrigin(origin, cfg.Frontend.CORSOrigins) {
				// Allow if requested with XMLHttpRequest or if referer is set
				if requestedWith == "XMLHttpRequest" || referer != "" || requestedWith == "" {
					c.Locals("client_type", "browser")
					return continueWithCountry(c, cfg)
				}
			} else {
				if !cfg.App.IsProduction() {
					c.Locals("client_type", "unknown")
					return continueWithCountry(c, cfg)
				}
				return utils.Forbidden(c, "Origin غير مصرح بالوصول")
			}
		}

		// 6. Public API access (cURL, Postman) without strict CORS
		if origin == "" && frontendKey == "" && authToken == "" {
			if !cfg.App.IsProduction() {
				c.Locals("client_type", "unknown")
				return continueWithCountry(c, cfg)
			}
			return utils.Forbidden(c, "غير مصرح بالوصول: يتطلب توثيق")
		}

		// Allow by default for development if we reach here
		if !cfg.App.IsProduction() {
			c.Locals("client_type", "unknown")
			logger.Debug("[FG] tier-fallback dev bypass",
				zap.String("path", path),
				zap.String("ip", clientIP),
				zap.String("user_agent", userAgent),
			)
			return continueWithCountry(c, cfg)
		}

		logger.Warn("[FG] request blocked",
			zap.String("path", path),
			zap.String("ip", clientIP),
			zap.String("origin", origin),
			zap.String("user_agent", userAgent),
		)
		return utils.Forbidden(c, "غير مصرح بالوصول")
	}
}

func isConfiguredAPIHost(c *fiber.Ctx, cfg *config.Config) bool {
	requestHost := strings.ToLower(hostWithoutPort(c.Hostname()))
	if requestHost == "" {
		return false
	}

	configuredHost := configuredAppHost(cfg.App.URL)
	if configuredHost != "" {
		return requestHost == configuredHost
	}

	return strings.HasPrefix(requestHost, "api.")
}

func configuredAppHost(appURL string) string {
	appURL = strings.TrimSpace(appURL)
	if appURL == "" {
		return ""
	}
	if u, err := url.Parse(appURL); err == nil && u.Host != "" {
		return strings.ToLower(hostWithoutPort(u.Host))
	}
	return strings.ToLower(hostWithoutPort(appURL))
}

// continueWithCountry sets the country database connection and proceeds
func continueWithCountry(c *fiber.Ctx, cfg *config.Config) error {
	countryHeader := c.Get("X-Country-Id")
	if countryHeader == "" {
		countryHeader = c.Query("country", "1")
	}

	countryID := database.CountryIDFromHeader(countryHeader)
	c.Locals("country_id", countryID)
	c.Locals("country_code", database.CountryCode(countryID))

	// Apply frontend rate limiting
	if cfg.Frontend.RateLimit {
		// Do not signal the limit through an error value: utils.TooManyRequests
		// returns nil once the 429 body is written, which let requests continue.
		if frontendRateLimited(c, cfg, countryID) {
			return utils.TooManyRequests(c)
		}
	}

	return c.Next()
}

// countFrontendRequest increments a visitor's counter. It is a variable so tests
// can run without Redis.
var countFrontendRequest = func(key string, window time.Duration) (int64, error) {
	rdb := database.GetRedis()
	ctx := context.Background()
	fullKey := rdb.Key("ratelimit", key)
	count, err := rdb.IncrBy(ctx, fullKey, 1)
	if err != nil {
		return 0, err
	}
	if count == 1 {
		_ = rdb.Expire(ctx, fullKey, window)
	}
	return count, nil
}

// frontendRateLimited reports whether this visitor exceeded the general limit
// for the requested path. Login, registration and AI endpoints have their own
// stricter limits (AuthRateLimit, PrefixRateLimit), which fail closed.
func frontendRateLimited(c *fiber.Ctx, cfg *config.Config, countryID database.CountryID) bool {
	clientIP := utils.GetClientIP(c)

	// The server's own address stands for every visitor at once (Astro called
	// without a visitor IP). One shared bucket would block the whole site.
	if isTrustedServerIP(cfg, clientIP) {
		return false
	}

	maxReqs := cfg.Frontend.RateLimitMax
	if c.Locals("client_type") == "frontend_marker" && cfg.Frontend.ProxyRateLimitMax > 0 {
		maxReqs = cfg.Frontend.ProxyRateLimitMax
	}
	who := clientIP
	mobile := c.Locals("client_type") == clientTypeMobile
	if mobile {
		key, isUser := mobileRateKey(c)
		who, maxReqs = "mobile:"+key, cfg.Mobile.GuestRateMax
		if isUser {
			maxReqs = cfg.Mobile.UserRateMax
		}
	}
	if limit, ok := c.Locals("rate_limit_max").(int); ok {
		maxReqs = limit
	}

	path := c.Path()
	// The app's sign-in is limited by AuthRateLimit, per account as well as per IP.
	if !mobile && (strings.Contains(path, "/auth/login") || strings.Contains(path, "/auth/register")) {
		maxReqs = cfg.Frontend.LoginRateLimit
	}
	if maxReqs <= 0 {
		return false
	}

	window := time.Duration(cfg.Frontend.RateLimitWindow) * time.Second
	if window <= 0 {
		window = time.Minute
	}

	count, err := countFrontendRequest(database.CountryCode(countryID)+":"+who+":"+path, window)
	if err != nil {
		// Fail open: this limit covers every public page, so failing closed
		// would turn a Redis outage into a full site outage.
		logger.Error("rate limit Redis error - general limit skipped",
			zap.String("ip", clientIP),
			zap.String("path", path),
			zap.Error(err),
		)
		return false
	}

	c.Set("X-RateLimit-Limit", fmt.Sprintf("%d", maxReqs))
	c.Set("X-RateLimit-Remaining", fmt.Sprintf("%d", max(0, maxReqs-int(count))))
	if int(count) > maxReqs {
		c.Set("Retry-After", fmt.Sprintf("%d", int(window.Seconds())))
		return true
	}
	return false
}

// isAllowedOrigin checks if origin is in the allowed list
func isAllowedOrigin(origin string, allowed []string) bool {
	for _, a := range allowed {
		if strings.TrimSpace(a) == origin {
			return true
		}
	}
	return false
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
