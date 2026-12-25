package services

import (
	"strings"

	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/repositories"
)

type MessageService interface {
	ListInbox(userID uint, search string, importantOnly bool, offset, limit int) ([]models.Message, int64, error)
	ListSent(userID uint, search string, importantOnly bool, offset, limit int) ([]models.Message, int64, error)
	ListDrafts(userID uint, search string, importantOnly bool, offset, limit int) ([]models.Message, int64, error)
	Stats(userID uint) (map[string]int64, error)
	SendMessage(senderID uint, recipientID uint, subject, body string) (*models.Message, error)
	SaveDraft(senderID uint, recipientID uint, subject, body string) (*models.Message, error)
	GetMessage(msgID uint64, userID uint) (*models.Message, error)
	MarkAsRead(msgID uint64, userID uint) error
	ToggleImportant(msgID uint64, userID uint) error
	DeleteMessage(msgID uint64, userID uint) error
}

type messageService struct {
	repo repositories.MessageRepository
}

func NewMessageService(repo repositories.MessageRepository) MessageService {
	return &messageService{repo: repo}
}

func populateRecipient(msg *models.Message, myID uint) {
	if msg.Conversation == nil {
		return
	}
	if msg.Conversation.User1ID == myID {
		msg.Recipient = msg.Conversation.User2
	} else {
		msg.Recipient = msg.Conversation.User1
	}
}

// HideMessageEmails removes the parties' email addresses from messages shown to
// members who do not manage users.
func HideMessageEmails(msgs []models.Message) {
	hide := func(users ...*models.User) {
		for _, user := range users {
			if user != nil {
				user.Email = ""
			}
		}
	}
	for i := range msgs {
		hide(msgs[i].Sender, msgs[i].Recipient)
		if conversation := msgs[i].Conversation; conversation != nil {
			hide(conversation.User1, conversation.User2)
		}
	}
}

func (s *messageService) ListInbox(userID uint, search string, importantOnly bool, offset, limit int) ([]models.Message, int64, error) {
	msgs, total, err := s.repo.ListInbox(userID, search, importantOnly, offset, limit)
	if err == nil {
		for i := range msgs {
			populateRecipient(&msgs[i], userID)
		}
	}
	return msgs, total, MapError(err)
}

func (s *messageService) ListSent(userID uint, search string, importantOnly bool, offset, limit int) ([]models.Message, int64, error) {
	msgs, total, err := s.repo.ListSent(userID, search, importantOnly, offset, limit)
	if err == nil {
		for i := range msgs {
			populateRecipient(&msgs[i], userID)
		}
	}
	return msgs, total, MapError(err)
}

func (s *messageService) ListDrafts(userID uint, search string, importantOnly bool, offset, limit int) ([]models.Message, int64, error) {
	msgs, total, err := s.repo.ListDrafts(userID, search, importantOnly, offset, limit)
	if err == nil {
		for i := range msgs {
			populateRecipient(&msgs[i], userID)
		}
	}
	return msgs, total, MapError(err)
}

func (s *messageService) Stats(userID uint) (map[string]int64, error) {
	stats, err := s.repo.Stats(userID)
	return stats, MapError(err)
}

func ensureMessageRecipientExists(recipientID uint) error {
	var user models.User
	return database.DB().Select("id").First(&user, recipientID).Error
}

func normalizeMessageSubject(subject string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return "بدون عنوان"
	}
	return subject
}

func normalizeMessageBody(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return " "
	}
	return body
}

func (s *messageService) SendMessage(senderID uint, recipientID uint, subject, body string) (*models.Message, error) {
	if err := ensureMessageRecipientExists(recipientID); err != nil {
		return nil, MapError(err)
	}

	conv, err := s.repo.FindOrCreateConversation(senderID, recipientID)
	if err != nil {
		return nil, MapError(err)
	}

	msg := &models.Message{
		ConversationID: conv.ID,
		SenderID:       senderID,
		Subject:        normalizeMessageSubject(subject),
		Body:           normalizeMessageBody(body),
		IsDraft:        false,
	}

	err = s.repo.CreateMessage(msg)
	return msg, MapError(err)
}

func (s *messageService) SaveDraft(senderID uint, recipientID uint, subject, body string) (*models.Message, error) {
	if err := ensureMessageRecipientExists(recipientID); err != nil {
		return nil, MapError(err)
	}

	conv, err := s.repo.FindOrCreateConversation(senderID, recipientID)
	if err != nil {
		return nil, MapError(err)
	}

	msg := &models.Message{
		ConversationID: conv.ID,
		SenderID:       senderID,
		Subject:        normalizeMessageSubject(subject),
		Body:           normalizeMessageBody(body),
		IsDraft:        true,
	}

	err = s.repo.CreateMessage(msg)
	return msg, MapError(err)
}

func (s *messageService) GetMessage(msgID uint64, userID uint) (*models.Message, error) {
	msg, err := s.repo.GetMessage(msgID, userID)
	if err != nil {
		return nil, MapError(err)
	}

	populateRecipient(msg, userID)

	if msg.SenderID != userID && !msg.Read {
		if err := s.repo.MarkAsRead(uint64(msg.ID), userID); err == nil {
			msg.Read = true
		}
	}

	return msg, nil
}

func (s *messageService) MarkAsRead(msgID uint64, userID uint) error {
	return s.repo.MarkAsRead(msgID, userID)
}

func (s *messageService) ToggleImportant(msgID uint64, userID uint) error {
	return s.repo.ToggleImportant(msgID, userID)
}

func (s *messageService) DeleteMessage(msgID uint64, userID uint) error {
	return s.repo.SoftDeleteMessage(msgID, userID)
}
