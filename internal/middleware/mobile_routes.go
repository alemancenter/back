package middleware

import (
	"regexp"
	"strings"
)

// mobileRoutes is everything the mobile app may call on the API host. A route
// that is not here does not exist for the app; each one listed still applies
// its own sign-in and permission checks.
var mobileRoutes = compileMobileRoutes(`
GET    /front/settings
GET    /school-classes
GET    /school-classes/:num
GET    /filter/subjects/:num
GET    /filter/semesters/:num
GET    /articles
GET    /articles/:num
POST   /articles/:num/increment-view
GET    /articles/file/:num/download-url
GET    /articles/download
GET    /categories
GET    /posts
GET    /posts/:num
GET    /posts/file/:num/download-url
GET    /posts/download
POST   /auth/register
POST   /auth/login
POST   /auth/refresh
POST   /auth/logout
POST   /auth/google/token
POST   /auth/apple/token
POST   /auth/password/forgot
POST   /auth/email/resend
POST   /auth/email/change
POST   /auth/account/delete
GET    /auth/user
PUT    /auth/profile
POST   /auth/push-token
DELETE /auth/push-token
GET    /dashboard/notifications
GET    /dashboard/notifications/latest
GET    /dashboard/notifications/stats
POST   /dashboard/notifications/read-all
POST   /dashboard/notifications/bulk
POST   /dashboard/notifications/:uuid/read
DELETE /dashboard/notifications/:uuid
`)

func compileMobileRoutes(table string) map[string]*regexp.Regexp {
	params := strings.NewReplacer(":num", `[0-9]+`, ":uuid", `[0-9a-fA-F-]{36}`)
	paths := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(table), "\n") {
		f := strings.Fields(line)
		paths[f[0]] = append(paths[f[0]], params.Replace(f[1]))
	}
	routes := make(map[string]*regexp.Regexp, len(paths))
	for method, list := range paths {
		routes[method] = regexp.MustCompile(`\A/api(?:` + strings.Join(list, "|") + `)\z`)
	}
	return routes
}

func isMobileRoute(method, path string) bool {
	re := mobileRoutes[method]
	return re != nil && re.MatchString(path)
}
