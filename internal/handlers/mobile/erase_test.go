package mobile

import (
	"os"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// Needs a throwaway MariaDB/MySQL database, for example
// TEST_MYSQL_DSN="root@unix(/tmp/m.sock)/erase_test"
func TestEraseContributionsWithMissingTables(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	run := func(sql string) {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	count := func(table string) (n int64) {
		if err := db.Table(table).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	comments := "CREATE TABLE comments (id int primary key, user_id int)"
	reactions := "CREATE TABLE reactions (id int primary key, user_id int, comment_id int)"
	cases := []struct {
		name   string
		tables []string
	}{
		{"both", []string{comments, reactions}},
		{"no reactions", []string{comments}},
		{"no comments", []string{reactions}},
		{"neither", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			run("DROP TABLE IF EXISTS comments, reactions")
			for _, sql := range c.tables {
				run(sql)
			}
			hasComments := db.Migrator().HasTable("comments")
			hasReactions := db.Migrator().HasTable("reactions")
			if hasComments {
				run("INSERT INTO comments VALUES (1,7),(2,8)")
			}
			if hasReactions {
				// own reaction, someone's reaction on own comment, unrelated
				run("INSERT INTO reactions VALUES (1,7,2),(2,8,1),(3,8,2)")
			}
			if err := db.Transaction(func(tx *gorm.DB) error { return eraseContributions(tx, 7) }); err != nil {
				t.Fatal(err)
			}
			if hasComments && count("comments") != 1 {
				t.Errorf("comments left: %d, want 1", count("comments"))
			}
			if hasReactions {
				want := int64(1)
				if !hasComments {
					want = 2 // only the member's own reaction can be told apart
				}
				if got := count("reactions"); got != want {
					t.Errorf("reactions left: %d, want %d", got, want)
				}
			}
		})
	}
}
