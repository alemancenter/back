package middleware

import (
	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/utils"
	"github.com/imanjo/fiber-api/pkg/logger"
	"go.uber.org/zap"
)

// AppCheckGate applies APP_CHECK_MODE to the app's own API under /api/mobile/v1,
// with the same answers as FrontendGuard gives on the shared routes: closed
// while the mode is off, 404 without a token, 403 for a bad one when enforced.
// Only a local copy (not production) may run with the mode off.
func AppCheckGate() fiber.Handler {
	cfg := config.Get()
	return appCheckGate(cfg, newMobileVerifier(cfg))
}

func appCheckGate(cfg *config.Config, v tokenVerifier) fiber.Handler {
	mode := cfg.Mobile.AppCheckMode
	if (mode == "" || mode == config.AppCheckOff) && !cfg.App.IsProduction() {
		return func(c *fiber.Ctx) error { return c.Next() }
	}
	return func(c *fiber.Ctx) error {
		token := c.Get(appCheckHeader)
		if v == nil || token == "" {
			return utils.NotFound(c)
		}
		if _, err := v.Verify(c.UserContext(), token); err != nil {
			logger.Warn("[AppCheck] token rejected", zap.String("mode", mode), zap.String("path", c.Path()), zap.String("ip", utils.GetClientIP(c)), zap.Error(err))
			if mode != config.AppCheckMonitor {
				return utils.ForbiddenCode(c, "APP_CHECK_FAILED", "تعذّر التحقق من التطبيق")
			}
		}
		return c.Next()
	}
}
