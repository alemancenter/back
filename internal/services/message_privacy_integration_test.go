package services

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/repositories"
)

func TestMessagePrivacy(t *testing.T) {
	db := atomicTestDB(t)
	if err := db.AutoMigrate(&models.User{}, &models.Conversation{}, &models.Message{}); err != nil {
		t.Fatal(err)
	}
	phone := "0790000000"
	db.Create(&[]models.User{{ID: 1, Name: "Sender", Email: "s@test.local", Phone: &phone}, {ID: 2, Name: "Recipient", Email: "r@test.local"}})
	db.Create(&models.Conversation{ID: 1, User1ID: 1, User2ID: 2})
	db.Create(&[]models.Message{{ID: 1, ConversationID: 1, SenderID: 1, Subject: "draft", Body: "b", IsDraft: true}, {ID: 2, ConversationID: 1, SenderID: 1, Subject: "sent", Body: "b"}})
	repo := repositories.NewMessageRepositoryWithDB(db)

	if _, err := repo.GetMessage(1, 2); err == nil {
		t.Fatal("recipient can read an unsent draft")
	}
	if _, err := repo.GetMessage(1, 1); err != nil {
		t.Fatalf("author lost their draft: %v", err)
	}
	if err := repo.SoftDeleteMessage(1, 2); err != nil {
		t.Fatal(err)
	}
	var draft models.Message
	db.First(&draft, 1)
	if draft.IsDeleted {
		t.Fatal("recipient deleted the author's draft")
	}
	msg, err := repo.GetMessage(2, 2)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(msg)
	if strings.Contains(string(raw), phone) {
		t.Fatalf("phone leaked: %s", raw)
	}
}

func TestHideMessageEmails(t *testing.T) {
	a, b := &models.User{ID: 1, Email: "a@x"}, &models.User{ID: 2, Email: "b@x"}
	msgs := []models.Message{{Sender: a, Recipient: b, Conversation: &models.Conversation{User1: a, User2: b}}}
	HideMessageEmails(msgs)
	raw, _ := json.Marshal(msgs)
	if strings.Contains(string(raw), "@x") {
		t.Fatalf("email leaked: %s", raw)
	}
}
