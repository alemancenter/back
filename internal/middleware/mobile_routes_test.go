package middleware

import (
	"strings"
	"testing"
)

const testUUID = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"

func TestMobileRoutes(t *testing.T) {
	allowed := `GET /api/front/settings
GET /api/school-classes
GET /api/school-classes/11
GET /api/filter/subjects/11
GET /api/filter/semesters/82
GET /api/articles
GET /api/articles/2457
POST /api/articles/2457/increment-view
GET /api/articles/file/9/download-url
GET /api/articles/download
GET /api/categories
GET /api/posts
GET /api/posts/17
GET /api/posts/file/9/download-url
GET /api/posts/download
POST /api/auth/register
POST /api/auth/login
POST /api/auth/refresh
POST /api/auth/logout
POST /api/auth/google/token
POST /api/auth/apple/token
POST /api/auth/password/forgot
POST /api/auth/email/resend
POST /api/auth/email/change
POST /api/auth/account/delete
GET /api/auth/user
PUT /api/auth/profile
POST /api/auth/push-token
DELETE /api/auth/push-token
GET /api/dashboard/notifications
GET /api/dashboard/notifications/latest
GET /api/dashboard/notifications/stats
POST /api/dashboard/notifications/read-all
POST /api/dashboard/notifications/bulk
POST /api/dashboard/notifications/` + testUUID + `/read
DELETE /api/dashboard/notifications/` + testUUID
	denied := `GET /api/dashboard/users
GET /api/dashboard/settings
POST /api/dashboard/notifications
POST /api/dashboard/notifications/broadcast
POST /api/dashboard/notifications/prune
DELETE /api/dashboard/notifications/broadcast
POST /api/articles
POST /api/posts
DELETE /api/posts/17
GET /api/dashboard/posts
GET /api/dashboard/categories
DELETE /api/articles/2457
GET /api/DASHBOARD/users
GET /api/articles/../dashboard/users
GET /api/articles/%2e%2e/dashboard/users
GET /api/articles//2457
GET /api/articles/abc
GET /api/articles/2457/
POST /api/auth/facebook/token
GET /metrics
GET /
HEAD /api/dashboard/users`
	for want, list := range map[bool]string{true: allowed, false: denied} {
		for _, line := range strings.Split(list, "\n") {
			method, path, _ := strings.Cut(line, " ")
			if got := isMobileRoute(method, path); got != want {
				t.Errorf("%s: got %v, want %v", line, got, want)
			}
		}
	}
}
