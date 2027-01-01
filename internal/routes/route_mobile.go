package routes

import (
	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/handlers/mobile"
	"github.com/imanjo/fiber-api/internal/middleware"
	"github.com/imanjo/fiber-api/internal/utils"
)

// registerMobileRoutes is the complete list of what the phone app can reach.
// Fields may be added to these replies, never removed or retyped: old versions
// of the app stay on phones for months. A breaking change needs a v2.
func registerMobileRoutes(app *fiber.App, h *Handlers) {
	m := h.Mobile
	// Opened by the phone's browser, which cannot send the app's headers.
	app.Get(mobile.Prefix+"/auth/:provider/start", middleware.IPGuard(), h.Auth.AppLoginStart)

	api := app.Group(mobile.Prefix, middleware.IPGuard(), middleware.AppCheckGate(), mobile.Gateway())
	api.Get("/config", m.Config)

	auth := api.Group("/auth")
	auth.Post("/register", m.Register)
	auth.Post("/login", m.Login)
	auth.Post("/exchange", m.Exchange)
	auth.Post("/refresh", m.Refresh)
	auth.Post("/logout", m.Logout)
	auth.Post("/forgot", m.ForgotPassword)
	auth.Get("/me", middleware.Auth(), m.Me)
	auth.Put("/me", middleware.Auth(), m.Rename)
	auth.Post("/verify/resend", middleware.Auth(), m.ResendVerification)
	auth.Post("/delete/code", middleware.Auth(), m.DeleteCode)
	auth.Post("/delete", middleware.Auth(), m.DeleteAccount)

	read := api.Group("", mobile.CountryReady())
	read.Get("/home", m.Home)
	read.Get("/classes", m.Classes)
	read.Get("/classes/:id", m.Class)
	read.Get("/articles", m.Articles)
	read.Get("/articles/:id", m.Article)
	read.Get("/categories", m.Categories)
	read.Get("/posts", m.Posts)
	read.Get("/posts/:id", m.Post)
	read.Get("/events", m.Events)
	read.Get("/files/:id/download", m.Download)

	read.Get("/bank", m.Bank)
	read.Get("/files", m.Files)

	read.Get("/teacher", middleware.Auth(), m.Teacher)
	// Before the group, whose subscription check covers everything under /teacher:
	// a text can still be reported after the subscription ends.
	read.Post("/teacher/ai/:id/report", middleware.Auth(), m.ReportGeneration)
	teacher := read.Group("/teacher", middleware.Auth(), middleware.RequireVerifiedEmail(), m.ActiveTeacher())
	teacher.Get("/files", m.TeacherFiles)
	teacher.Get("/files/:id/download", h.TeacherSubscription.DownloadPremiumVaultFile)
	teacher.Get("/ai", m.Generations)
	teacher.Post("/ai", m.Generate)

	read.Get("/comments", middleware.OptionalAuth(), m.Comments)
	read.Post("/comments", middleware.Auth(), m.CreateComment)
	read.Delete("/comments/:id", middleware.Auth(), m.DeleteComment)
	// Three reports hide a comment, so a report needs an address that was proven.
	read.Post("/comments/:id/report", middleware.Auth(), middleware.RequireVerifiedEmail(), m.ReportComment)
	read.Get("/blocks", middleware.Auth(), m.Blocks)
	read.Post("/blocks/:id", middleware.Auth(), m.Block)
	read.Delete("/blocks/:id", middleware.Auth(), m.Unblock)

	// Never fall through to the site's API.
	app.All(mobile.Prefix+"/*", func(c *fiber.Ctx) error { return utils.NotFound(c) })
}
