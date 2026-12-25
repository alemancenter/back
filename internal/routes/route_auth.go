package routes

import (
	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/middleware"
)

// registerAuthRoutes handles user authentication, profile management,
// roles, permissions, and users management from the dashboard.
func registerAuthRoutes(api, dash fiber.Router, h *Handlers) {
	// =====================
	// AUTH ROUTES
	// =====================
	authGroup := api.Group("/auth")

	// Auth rate limiting is applied centrally by Setup() before routing.
	authGroup.Post("/check-email", h.Auth.CheckEmail)
	authGroup.Post("/email/preflight", h.Auth.EmailPreflight)
	authGroup.Post("/register", middleware.FeatureFlagGate(h.SettingsSvc, "enable_registration", "REGISTRATION_DISABLED", "تسجيل الحسابات الجديدة موقوف حاليًا"), h.Auth.Register)
	authGroup.Post("/login", h.Auth.Login)
	authGroup.Post("/refresh", h.Auth.RefreshToken)
	authGroup.Post("/password/forgot", h.Auth.ForgotPassword)

	authGroup.Get("/google/redirect", h.Auth.GoogleRedirect)
	authGroup.Get("/google/callback", h.Auth.GoogleCallback)
	authGroup.Post("/google/token", h.Auth.GoogleTokenLogin)
	authGroup.Get("/facebook/redirect", h.Auth.FacebookRedirect)
	authGroup.Get("/facebook/callback", h.Auth.FacebookCallback)
	authGroup.Post("/facebook/token", h.Auth.FacebookTokenLogin)
	authGroup.Post("/password/reset", h.Auth.ResetPassword)
	authGroup.Get("/email/verify/:id/:hash", h.Auth.VerifyEmail)

	// Logout must work with an expired access token too, otherwise the refresh
	// token stays valid. It only revokes the tokens the caller presents.
	authGroup.Post("/logout", h.Auth.Logout)

	// Authenticated auth routes
	authSecure := authGroup.Group("", middleware.Auth(), middleware.UpdateLastActivity())
	authSecure.Get("/user", h.Auth.Me)
	authSecure.Put("/profile", middleware.RequireVerifiedEmail(), h.Auth.UpdateProfile)
	authSecure.Post("/email/resend", h.Auth.ResendVerification)
	authSecure.Post("/email/change", h.Auth.ChangeUnverifiedEmail)
	authSecure.Post("/account/delete", middleware.RequireVerifiedEmail(), h.Auth.DeleteAccount)
	authSecure.Post("/push-token", middleware.RequireVerifiedEmail(), h.Auth.RegisterPushToken)
	authSecure.Delete("/push-token", middleware.RequireVerifiedEmail(), h.Auth.DeletePushToken)

	// Public team page — no auth required
	api.Get("/team", h.Users.Team)

	// User Routes
	userRoutes := api.Group("/user", middleware.Auth(), middleware.RequireVerifiedEmail(), middleware.UpdateLastActivity())

	// Roles (view only)
	userRoutes.Get("/roles", h.Roles.ListRoles)
	userRoutes.Get("/roles/:id", h.Roles.GetRole)

	// User search (for messaging — requires only auth, not manage users)
	userRoutes.Get("/search", h.Users.Search)

	// =====================
	// ADMIN DASHBOARD ROUTES
	// =====================

	// Roles & Permissions
	dashRoles := dash.Group("/roles", middleware.Can("manage roles"))
	dashRoles.Get("", h.Roles.ListRoles)
	dashRoles.Post("", h.Roles.CreateRole)
	dashRoles.Get("/:id", h.Roles.GetRole)
	dashRoles.Put("/:id", h.Roles.UpdateRole)
	dashRoles.Delete("/:id", h.Roles.DeleteRole)

	dashPermissions := dash.Group("/permissions", middleware.Can("manage roles"))
	dashPermissions.Get("", h.Roles.ListPermissions)
	dashPermissions.Post("", h.Roles.CreatePermission)
	dashPermissions.Put("/:id", h.Roles.UpdatePermission)
	dashPermissions.Delete("/:id", h.Roles.DeletePermission)

	// Users management
	dashUsers := dash.Group("/users", middleware.Can("manage users"))
	dashUsers.Get("/search", h.Users.Search)
	dashUsers.Post("/bulk-delete", h.Users.BulkDelete)
	dashUsers.Post("/update-status", h.Users.UpdateStatus)
	dashUsers.Get("", h.Users.List)
	dashUsers.Post(
		"",
		middleware.Can("manage roles"),
		h.Users.Create,
	)

	dashUsers.Put(
		"/:user/roles-permissions",
		middleware.Can("manage roles"),
		h.Users.UpdateRolesPermissions,
	)
	dashUsers.Get("/:user/activity", h.Users.Activity)
	dashUsers.Get("/:user", h.Users.Show)
	dashUsers.Put("/:user", h.Users.Update)
	dashUsers.Delete("/:user", h.Users.Delete)
}
