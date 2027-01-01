package mobile

import (
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/services"
)

type loginStub struct {
	services.AuthService
	tries int
}

func (s *loginStub) Login(_, _, _, _, _, _ string) (*models.User, string, error) {
	s.tries++
	return nil, "", services.ErrInvalidCredentials
}

// Different spellings of one address must share one limit: the database finds
// the same account for all of them.
func TestLoginLimitIgnoresSpelling(t *testing.T) {
	counts := map[string]int64{}
	original := countHit
	countHit = func(k string, _ time.Duration) (int64, error) { counts[k]++; return counts[k], nil }
	defer func() { countHit = original }()
	for name, spell := range map[string]func(int) string{
		"same":      func(int) string { return "victim@gmail.com" },
		"spaces":    func(i int) string { return "victim@gmail.com" + strings.Repeat(" ", i) },
		"tabs":      func(i int) string { return strings.Repeat(`\t`, i) + "victim@gmail.com" },
		"case":      func(i int) string { return strings.ToUpper("victim@gmail.com"[:i%16]) + "victim@gmail.com"[i%16:] },
		"accents":   func(i int) string { return "v" + string(rune(0xe8+i%4)) + "ctim@gmail.com" },
		"invisible": func(i int) string { return "victim" + strings.Repeat("\u200b", i) + "@gmail.com" },
		"control":   func(i int) string { return "victim" + strings.Repeat(`\u0001`, i) + "@gmail.com" },
	} {
		clear(counts)
		stub := &loginStub{}
		h := &Handler{auth: stub}
		app := fiber.New()
		n := 0
		app.Post("/l", func(c *fiber.Ctx) error {
			n++
			c.Locals("installation", fmt.Sprintf("installation-%08d", n))
			return h.Login(c)
		})
		for i := 0; i < 40; i++ {
			r := httptest.NewRequest("POST", "/l", strings.NewReader(`{"email":"`+spell(i)+`","password":"x"}`))
			r.Header.Set("Content-Type", "application/json")
			if _, err := app.Test(r); err != nil {
				t.Fatal(err)
			}
		}
		if stub.tries > 5 {
			t.Errorf("%s: %d tries reached the account, want at most 5", name, stub.tries)
		}
	}
}

func TestOrdinaryAddressesAreAccepted(t *testing.T) {
	for _, ok := range []string{"a@b.co", "first.last+tag@sub.example.com", "x_1-2@gmail.com"} {
		if !emailPattern.MatchString(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "a@b", "a b@c.co", "a@@b.co", "a@b.co ", "á@b.co"} {
		if emailPattern.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestGenerationReportHoldsNoMemberData(t *testing.T) {
	m := generationReport(models.TeacherAIGeneration{ID: 9, UserID: 77123, ToolType: "exam", Title: "الكسور", Output: strings.Repeat("س", 5000)}, "offensive")
	if m.Email != "" || m.Phone != "" || strings.Contains(m.Message, "77123") {
		t.Errorf("member data in report: %+v", m)
	}
	if !strings.Contains(m.Subject, "مسيء") || !strings.Contains(m.Message, "رقم النص: 9") || len([]rune(m.Message)) > 4200 {
		t.Errorf("report: %s / %d", m.Subject, len([]rune(m.Message)))
	}
}

func TestRemoveMarkedFilesTouchesOneMember(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, d := range []string{"user-7/file-1", "user-77/file-1"} {
		if err := os.MkdirAll("storage/private/teacher-watermarked/"+d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := services.RemoveTeacherWatermarkedFiles(7); err != nil {
		t.Fatal(err)
	}
	if err := services.RemoveTeacherWatermarkedFiles(0); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir("storage/private/teacher-watermarked")
	if len(left) != 1 || left[0].Name() != "user-77" {
		t.Errorf("left: %v", left)
	}
}
