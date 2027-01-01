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

func TestEraseAccountLeavesNothingOfTheMember(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
	if err != nil {
		t.Fatal(err)
	}
	perMember := []string{"teacher_premium_downloads", "teacher_notifications", "teacher_expiry_notifications", "teacher_ai_generations", "email_verification_reminders"}
	for _, table := range append([]string{"users", "subscription_orders"}, perMember...) {
		if err := db.Exec("DROP TABLE IF EXISTS " + table).Error; err != nil {
			t.Fatal(err)
		}
		cols := "id int primary key auto_increment, user_id int, payer_name varchar(50), phone varchar(50), watermark_text text, updated_at datetime, deleted_at datetime"
		if err := db.Exec("CREATE TABLE " + table + " (" + cols + ")").Error; err != nil {
			t.Fatal(err)
		}
		for _, id := range []int{7, 8} {
			if err := db.Exec("INSERT INTO "+table+" (id, user_id, payer_name, phone, watermark_text) VALUES (?,?,'name','079','name')", id, id).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return eraseAccount(tx, 7) }); err != nil {
		t.Fatal(err)
	}
	for _, table := range append([]string{"users"}, perMember...) {
		var ids []int
		db.Table(table).Pluck("user_id", &ids)
		if len(ids) != 1 || ids[0] != 8 {
			t.Errorf("%s holds rows of %v, want only member 8", table, ids)
		}
	}
	var kept int64
	db.Table("subscription_orders").Where("user_id = 7 AND payer_name = '' AND phone = ''").Count(&kept)
	if kept != 1 {
		t.Error("the paid order must stay without name and phone")
	}
}
