package mobile

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/models"
)

func ptr(s string) *string { return &s }

// Another member's contact details must not be able to reach a reply.
func TestAuthorRevealsNoContactDetails(t *testing.T) {
	u := &models.User{ID: 7, Name: "ليلى", Email: "private@example.com", Phone: ptr("0790001112"), GoogleID: ptr("gid-1"), FacebookID: ptr("fid-1"), ProfilePhotoPath: ptr("profiles/a.jpg")}
	raw, _ := json.Marshal(CommentItem{ID: 1, Body: "x", Author: author(u)})
	for _, secret := range []string{"private@example.com", "0790001112", "gid-1", "fid-1"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("reply contains %s: %s", secret, raw)
		}
	}
	var got struct{ Author map[string]any }
	_ = json.Unmarshal(raw, &got)
	for key := range got.Author {
		if key != "id" && key != "name" && key != "photo" {
			t.Fatalf("unexpected author field %q", key)
		}
	}
}

func TestBlocksDropScriptsAndUnsafeLinks(t *testing.T) {
	raw, _ := json.Marshal(Blocks(`<p onclick="x()">نص <a href="javascript:alert(1)">رابط</a><script>steal()</script><style>p{}</style></p>
<img src="data:image/svg+xml,evil"><img src="/storage/images/a.png" alt="صورة"><iframe src="https://www.youtube.com/embed/abc"></iframe>
<iframe src="javascript:evil()"></iframe><a href="/jo/posts">الموقع</a>`))
	s := string(raw)
	for _, bad := range []string{"javascript", "steal", "evil", "onclick", "p{}"} {
		if strings.Contains(s, bad) {
			t.Fatalf("unsafe %q kept: %s", bad, s)
		}
	}
	for _, want := range []string{"/storage/images/a.png", "watch?v=abc", "https://imanjo.com/jo/posts"} {
		if !strings.Contains(s, want) {
			t.Fatalf("%q missing: %s", want, s)
		}
	}
}

func TestBlocksKeepStructure(t *testing.T) {
	got := Blocks(`<h1>عنوان</h1>نص<br>سطر<ol><li><p>أول</p></li><li>ثانٍ</li></ol><table><tr><th>أ</th><td>ب</td></tr></table><p>&nbsp;</p>`)
	kinds := []string{}
	for _, b := range got {
		kinds = append(kinds, b.Type+b.Mark)
	}
	if strings.Join(kinds, " ") != "heading paragraph item1. item2. table" {
		t.Fatalf("blocks: %v", kinds)
	}
	if got[0].Level != 2 || got[1].Runs[0].Text != "نص\nسطر" || got[4].Rows[0][1] != "ب" {
		t.Fatalf("content: %+v", got)
	}
}

func TestAssetURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://imanjo.com/storage/a.png": "/storage/a.png", "images/a.png": "/storage/images/a.png", "/storage/a b.png": "/storage/a%20b.png",
		"https://cdn.example.com/x.jpg": "https://cdn.example.com/x.jpg", "javascript:alert(1)": "", "data:image/png;base64,xx": "", "": "",
	} {
		if got := assetURL(in); got != want {
			t.Errorf("assetURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGatewayHeadersAndLimits(t *testing.T) {
	counts := map[string]int64{}
	original := countHit
	countHit = func(key string, _ time.Duration) (int64, error) { counts[key]++; return counts[key], nil }
	defer func() { countHit = original }()
	app := fiber.New()
	app.Get("/x", Gateway(), func(c *fiber.Ctx) error { return c.SendString("ok") })
	call := func(id, country string) int {
		r := httptest.NewRequest("GET", "/x", nil)
		r.Header.Set("X-Installation-Id", id)
		r.Header.Set("X-Country-Id", country)
		res, err := app.Test(r)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	a, b := "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	for _, bad := range [][2]string{{"", "1"}, {"short", "1"}, {a, ""}, {a, "9"}, {a + "';--", "1"}} {
		if got := call(bad[0], bad[1]); got != 400 {
			t.Errorf("%v: got %d", bad, got)
		}
	}
	for i := 0; i < readsPerInstallation; i++ {
		if got := call(a, "1"); got != 200 {
			t.Fatalf("request %d: got %d", i, got)
		}
	}
	if call(a, "1") != 429 {
		t.Error("limit per installation not applied")
	}
	if call(b, "1") != 200 {
		t.Error("a second phone on the same address was blocked")
	}
}

func TestDevToolsNeverInProduction(t *testing.T) {
	t.Setenv("MOBILE_DEV_LOGIN", "true")
	for _, tc := range []struct {
		env, url string
		want     bool
	}{{"local", "http://localhost:8090", true}, {"production", "http://localhost:8090", false}, {"local", "https://api.imanjo.com", false}} {
		if got := DevTools(&config.Config{App: config.AppConfig{Env: tc.env, URL: tc.url}}); got != tc.want {
			t.Errorf("%s %s: %v", tc.env, tc.url, got)
		}
	}
	for raw, want := range map[string][2]bool{"imanjo://auth": {true, true}, "exp://192.168.1.5:8081/--/auth": {false, true}, "https://evil.example/": {false, false}, "imanjo://auth.evil": {false, false}, "http://localhost:8081.evil.example/": {false, false}} {
		if ReturnAllowed(raw, false) != want[0] || ReturnAllowed(raw, true) != want[1] {
			t.Errorf("ReturnAllowed(%q)", raw)
		}
	}
}

// A new installation id costs an attacker nothing, so what sends mail or tries
// passwords needs a low ceiling per address too.
func TestSignInCeilingPerAddress(t *testing.T) {
	counts := map[string]int64{}
	original := countHit
	countHit = func(key string, _ time.Duration) (int64, error) { counts[key]++; return counts[key], nil }
	defer func() { countHit = original }()
	for name, allowed := range map[string]int{"register": 30, "forgot": 30, "login": 100, "exchange": 300} {
		clear(counts)
		app := fiber.New()
		n := 0
		app.Get("/x", func(c *fiber.Ctx) error {
			n++
			c.Locals("installation", fmt.Sprintf("installation-%08d", n)) // a fresh one each time
			if signInLimit(c, name, fmt.Sprintf("a%d@gmail.com", n), 3, time.Hour) {
				return c.SendStatus(429)
			}
			return c.SendStatus(200)
		})
		for i := 1; i <= allowed+1; i++ {
			res, err := app.Test(httptest.NewRequest("GET", "/x", nil))
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{true: 200, false: 429}[i <= allowed]; res.StatusCode != want {
				t.Fatalf("%s request %d: got %d, want %d", name, i, res.StatusCode, want)
			}
		}
	}
}
