package middleware

import (
	"context"
	"fmt"
	"net/http"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/appcheck"
	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
	"github.com/imanjo/fiber-api/pkg/logger"
	"go.uber.org/zap"
)

const (
	appCheckHeader   = "X-Firebase-AppCheck"
	clientTypeMobile = "mobile_app"
)

type tokenVerifier interface {
	Verify(ctx context.Context, token string) (string, error)
}

// newMobileVerifier returns nil, which keeps the app out, unless App Check is
// switched on and fully configured.
func newMobileVerifier(cfg *config.Config) tokenVerifier {
	m := cfg.Mobile
	switch m.AppCheckMode {
	case "", config.AppCheckOff:
		return nil
	case config.AppCheckMonitor, config.AppCheckEnforce:
	default:
		logger.Error("APP_CHECK_MODE is not off, monitor or enforce - mobile app access is off", zap.String("mode", m.AppCheckMode))
		return nil
	}
	var ids []string
	for _, id := range m.AppIDs {
		if id != "" {
			ids = append(ids, id)
		}
	}
	if m.ProjectNumber == "" || len(ids) == 0 {
		logger.Error("App Check needs FIREBASE_PROJECT_NUMBER and APP_CHECK_APP_IDS - mobile app access is off")
		return nil
	}
	return appcheck.NewVerifier(m.ProjectNumber, ids, appcheck.NewRemoteKeys(appcheck.DefaultJWKSURL, http.DefaultClient))
}

type mobileAccess int

const (
	notMobile mobileAccess = iota
	mobileAllowed
	mobileRejected
)

// checkMobile reports whether this is the mobile app calling one of its routes.
// Monitor mode lets unproven requests through, but only to those same routes.
func checkMobile(c *fiber.Ctx, cfg *config.Config, v tokenVerifier) mobileAccess {
	mode := cfg.Mobile.AppCheckMode
	if v == nil || (mode != config.AppCheckMonitor && mode != config.AppCheckEnforce) {
		return notMobile
	}
	token := c.Get(appCheckHeader)
	if token == "" || !isMobileRoute(c.Method(), c.Path()) {
		return notMobile
	}
	if _, err := v.Verify(c.UserContext(), token); err != nil {
		logger.Warn("[AppCheck] token rejected",
			zap.String("mode", mode),
			zap.String("path", c.Path()),
			zap.String("ip", utils.GetClientIP(c)),
			zap.Error(err),
		)
		if mode == config.AppCheckEnforce {
			return mobileRejected
		}
	}
	return mobileAllowed
}

// mobileRateKey counts signed-in users one by one, because a school or a phone
// network shares one address. Only a token we issued earns its own bucket.
func mobileRateKey(c *fiber.Ctx) (key string, isUser bool) {
	if token := authTokenFromRequest(c); token != "" {
		if claims, err := services.NewJWTService().ValidateToken(token); err == nil && claims.UserID != 0 {
			return fmt.Sprintf("user:%d", claims.UserID), true
		}
	}
	return "ip:" + utils.GetClientIP(c), false
}
