package models

import "time"

// MobileSession is one signed-in installation of the phone app. It lives in the
// primary (Jordan) database next to users. Only token hashes are stored.
type MobileSession struct {
	ID     uint `gorm:"primaryKey"`
	UserID uint `gorm:"not null;index"`
	// TokenHash is the current refresh token. PrevTokenHash is the one it replaced,
	// accepted for a short time so a reply lost on a weak network does not sign
	// the student out.
	TokenHash      string    `gorm:"type:char(64);not null;uniqueIndex"`
	PrevTokenHash  string    `gorm:"type:char(64);not null;default:'';index"`
	RotatedAt      time.Time `gorm:"not null"`
	AuthVersion    uint64    `gorm:"not null;default:0"`
	InstallationID string    `gorm:"type:varchar(64);not null;index"`
	Platform       string    `gorm:"type:varchar(20);not null;default:''"`
	ExpiresAt      time.Time `gorm:"not null;index"`
	RevokedAt      *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (MobileSession) TableName() string { return "mobile_sessions" }

// CommentReport is one reader's report of a comment. Primary database.
type CommentReport struct {
	ID         uint   `gorm:"primaryKey"`
	Country    string `gorm:"type:varchar(10);not null;uniqueIndex:uq_comment_report,priority:1"`
	CommentID  uint   `gorm:"not null;uniqueIndex:uq_comment_report,priority:2"`
	ReporterID uint   `gorm:"not null;uniqueIndex:uq_comment_report,priority:3;index"`
	Reason     string `gorm:"type:varchar(40);not null"`
	CreatedAt  time.Time
}

func (CommentReport) TableName() string { return "comment_reports" }

// UserBlock hides one member's comments from another. Primary database.
type UserBlock struct {
	ID        uint `gorm:"primaryKey"`
	UserID    uint `gorm:"not null;uniqueIndex:uq_user_block,priority:1"`
	BlockedID uint `gorm:"not null;uniqueIndex:uq_user_block,priority:2"`
	CreatedAt time.Time
}

func (UserBlock) TableName() string { return "user_blocks" }
