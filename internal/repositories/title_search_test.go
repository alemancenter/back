package repositories

import (
	"reflect"
	"strings"
	"testing"

	"github.com/imanjo/fiber-api/internal/models"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestSearchTerms(t *testing.T) {
	cases := map[string][]string{
		"اختبار رياضيات":      {"اختبار", "رياضيات"},
		"  اختبار   اختبار  ": {"اختبار"},
		"   ":                 {},
		"":                    {},
		"100% a_b":            {`100\%`, `a\_b`},
		`a\b`:                 {`a\\b`},
		"1 2 3 4 5 6 7 8":     {"1", "2", "3", "4", "5", "6"},
	}
	for in, want := range cases {
		if got := searchTerms(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %v, want %v", in, got, want)
		}
	}
}

func dryRun(t *testing.T, q string) *gorm.Statement {
	t.Helper()
	db, err := gorm.Open(mysql.New(mysql.Config{DSN: "u:p@tcp(127.0.0.1:1)/x", SkipInitializeWithVersion: true}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	var out []models.Article
	return applyTitleSearch(db.Model(&models.Article{}).Where("status = ?", 1), q).Find(&out).Statement
}

func TestTitleSearchMatchesEveryWord(t *testing.T) {
	st := dryRun(t, "اختبار رياضيات")
	if got := strings.Count(st.SQL.String(), "title LIKE ?"); got != 2 || strings.Contains(st.SQL.String(), " OR ") {
		t.Fatalf("SQL: %s", st.SQL.String())
	}
	if want := []any{1, "%اختبار%", "%رياضيات%"}; !reflect.DeepEqual(st.Vars, want) {
		t.Fatalf("vars %v", st.Vars)
	}
	if sql := dryRun(t, "  ").SQL.String(); strings.Contains(sql, "LIKE") {
		t.Fatalf("blank search filtered: %s", sql)
	}
}
