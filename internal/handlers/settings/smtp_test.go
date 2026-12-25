package settings

import (
	"testing"

	"github.com/imanjo/fiber-api/internal/config"
)

func TestStoredMailPasswordNeverGoesToAnotherServer(t *testing.T) {
	stored := config.MailConfig{Host: "mail.imanjo.com", Port: 587, Username: "noreply", Password: "stored-secret"}
	cases := []struct {
		name    string
		req     smtpRequest
		want    string
		wantErr bool
	}{
		{"same server, masked password", smtpRequest{Host: "Mail.imanjo.com ", Port: "587", Username: "noreply", Password: settingsSecretMask}, "stored-secret", false},
		{"empty form uses stored settings", smtpRequest{}, "stored-secret", false},
		{"other host", smtpRequest{Host: "evil.example"}, "", true},
		{"other port", smtpRequest{Port: "2525"}, "", true},
		{"other user", smtpRequest{Username: "someone"}, "", true},
		{"other host with its own password", smtpRequest{Host: "smtp.other.com", Password: "typed"}, "typed", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mailConfigFromRequest(stored, tc.req)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v", err)
			}
			if err == nil && got.Password != tc.want {
				t.Fatalf("password=%q want %q", got.Password, tc.want)
			}
		})
	}
}

func TestSavingNewMailServerRequiresPassword(t *testing.T) {
	stored := config.MailConfig{Host: "mail.imanjo.com", Port: 587, Username: "noreply", Password: "stored-secret"}
	if err := requireMailPasswordOnServerChange(stored, map[string]string{"mail_host": "evil.example"}); err == nil {
		t.Fatal("changing the host must require the password")
	}
	for _, ok := range []map[string]string{
		{"site_name": "x"},
		{"mail_host": "mail.imanjo.com", "mail_port": "587", "mail_username": "noreply"},
		{"mail_host": "smtp.other.com", "mail_password": "typed"},
	} {
		if err := requireMailPasswordOnServerChange(stored, ok); err != nil {
			t.Fatalf("%v: %v", ok, err)
		}
	}
	if err := requireMailPasswordOnServerChange(config.MailConfig{Host: "localhost"}, map[string]string{"mail_host": "smtp.other.com"}); err != nil {
		t.Fatalf("nothing stored to protect: %v", err)
	}
}

// The dashboard shows database values over the environment file, and resubmits
// the whole form. A mismatch between the two must not block unrelated saves.
func TestDashboardValuesAreTheBaseline(t *testing.T) {
	env := config.MailConfig{Host: "localhost", Port: 587, Username: "env", Password: "env-secret"}
	db := map[string]string{"mail_host": "mail.imanjo.com", "mail_port": "465", "mail_username": "noreply", "mail_password": "db-secret"}
	shown := overlayMailSettings(env, db)
	if shown.Host != "mail.imanjo.com" || shown.Port != 465 || shown.Password != "db-secret" {
		t.Fatalf("unexpected baseline: %+v", shown)
	}
	form := map[string]string{"site_name": "x", "mail_host": "mail.imanjo.com", "mail_port": "465", "mail_username": "noreply"}
	if err := requireMailPasswordOnServerChange(shown, form); err != nil {
		t.Fatalf("unchanged form rejected: %v", err)
	}
	// Same server in both places: the environment file is the active one.
	if got := overlayMailSettings(config.MailConfig{Host: "h", Password: "new"}, map[string]string{"mail_host": "h", "mail_password": "old"}); got.Password != "new" {
		t.Fatalf("stale database password used: %q", got.Password)
	}
}

func TestBounceMailboxFollowsTheSameRule(t *testing.T) {
	stored := config.MailConfig{Bounce: config.BounceMboxConfig{Host: "imap.imanjo.com", Port: 993, Username: "b", Password: "stored"}}
	if err := requireMailPasswordOnServerChange(stored, map[string]string{"bounce_imap_host": "evil.example"}); err == nil {
		t.Fatal("changing the IMAP host must require its password")
	}
	if err := requireMailPasswordOnServerChange(stored, map[string]string{"bounce_imap_host": "imap.imanjo.com", "bounce_imap_port": "993"}); err != nil {
		t.Fatal(err)
	}
}
