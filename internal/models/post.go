package models

import (
	"fmt"
	"time"
)

// The kinds of posts. News has its own list, its own public address and no
// sections; it shares the table, images, attachments and SEO with posts.
const (
	PostKindPost = "post"
	PostKindNews = "news"
)

// PostPath is the public address of a post or a news item. The website redirects
// an item opened at the other kind's address.
func PostPath(country, kind string, id uint) string {
	if kind == PostKindNews {
		return fmt.Sprintf("/%s/news/%d", country, id)
	}
	return fmt.Sprintf("/%s/posts/%d", country, id)
}

// PostEditPath is the dashboard address for editing a post or a news item.
func PostEditPath(kind string, id uint) string {
	if kind == PostKindNews {
		return fmt.Sprintf("/dashboard/news/%d/edit", id)
	}
	return fmt.Sprintf("/dashboard/posts/%d/edit", id)
}

// Post represents a post in a section, or an educational news item
type Post struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	CategoryID      *uint     `gorm:"index" json:"category_id,omitempty"`
	Kind            string    `gorm:"type:varchar(20);not null;default:'post';index:idx_posts_kind" json:"kind"`
	Title           string    `gorm:"type:varchar(500);not null" json:"title"`
	Slug            string    `gorm:"type:varchar(550);unique" json:"slug"`
	Content         string    `gorm:"type:longtext" json:"content"`
	Image           *string   `gorm:"type:varchar(500)" json:"image,omitempty"`
	Alt             *string   `gorm:"type:varchar(255)" json:"alt,omitempty"`
	IsActive        bool      `gorm:"default:true" json:"is_active"`
	IsFeatured      bool      `gorm:"default:false" json:"is_featured"`
	Views           int       `gorm:"default:0" json:"views"`
	Country         string    `gorm:"type:varchar(10);default:'jo'" json:"country"`
	Keywords        *string   `gorm:"type:text" json:"keywords,omitempty"`
	MetaDescription *string   `gorm:"type:varchar(500)" json:"meta_description,omitempty"`
	AuthorID        *uint     `gorm:"index" json:"author_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	// Relationships
	Category    *Category `gorm:"foreignKey:CategoryID" json:"category,omitempty"`
	Author      *User     `gorm:"foreignKey:AuthorID" json:"author,omitempty"`
	Comments    []Comment `gorm:"polymorphic:Commentable" json:"comments,omitempty"`
	KeywordsRel []Keyword `gorm:"many2many:post_keyword" json:"keywords_rel,omitempty"`
	Files       []File    `gorm:"foreignKey:PostID" json:"files,omitempty"`

	// Computed
	ImageURL string `gorm:"-" json:"image_url,omitempty"`
}

// PostFilter is used to filter posts
type PostFilter struct {
	CategoryID *uint
	Search     string
	Featured   string
	IsActive   *bool
	Kind       string // empty means every kind
}

func (Post) TableName() string { return "posts" }

// PostKeyword is the pivot table
type PostKeyword struct {
	PostID    uint `gorm:"primaryKey"`
	KeywordID uint `gorm:"primaryKey"`
}

func (PostKeyword) TableName() string { return "post_keyword" }
