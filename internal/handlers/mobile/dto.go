package mobile

import (
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/imanjo/fiber-api/internal/models"
)

// Author is all that anyone may learn about another member.
type Author struct {
	ID    uint   `json:"id"`
	Name  string `json:"name"`
	Photo string `json:"photo,omitempty"`
}

type Named struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type SubjectItem struct {
	Named
	Articles int64 `json:"articles"`
}

type FileItem struct {
	ID       uint   `json:"id"`
	Name     string `json:"name"`
	Ext      string `json:"ext"`
	Mime     string `json:"mime"`
	Size     int64  `json:"size"`
	Category string `json:"category"`
	Locked   bool   `json:"locked"` // needs the teacher subscription
}

type ArticleItem struct {
	ID         uint       `json:"id"`
	Title      string     `json:"title"`
	Summary    string     `json:"summary,omitempty"`
	ClassID    string     `json:"class_id,omitempty"`
	Subject    *Named     `json:"subject,omitempty"`
	Semester   *Named     `json:"semester,omitempty"`
	FileCount  int        `json:"file_count"`
	Categories []string   `json:"categories"`
	Views      int        `json:"views"`
	Date       *time.Time `json:"date,omitempty"`
}

type ArticlePage struct {
	ArticleItem
	Blocks []Block    `json:"blocks"`
	Files  []FileItem `json:"files"`
	URL    string     `json:"url"`
}

type PostItem struct {
	ID       uint      `json:"id"`
	Kind     string    `json:"kind"` // post or news
	Title    string    `json:"title"`
	Summary  string    `json:"summary,omitempty"`
	Image    string    `json:"image,omitempty"`
	Category *Named    `json:"category,omitempty"`
	Views    int       `json:"views"`
	Date     time.Time `json:"date"`
}

type PostPage struct {
	PostItem
	Author *Author    `json:"author,omitempty"`
	Blocks []Block    `json:"blocks"`
	Files  []FileItem `json:"files"`
	URL    string     `json:"url"`
}

type EventItem struct {
	ID          uint      `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Date        time.Time `json:"date"`
}

type CommentItem struct {
	ID      uint      `json:"id"`
	Body    string    `json:"body"`
	Author  Author    `json:"author"`
	Mine    bool      `json:"mine"`
	Pending bool      `json:"pending"`
	Date    time.Time `json:"date"`
}

// Me is the member's own account, so it may hold their own email.
type Me struct {
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	Verified    bool   `json:"verified"`
	Photo       string `json:"photo,omitempty"`
	HasPassword bool   `json:"has_password"`
}

// The database holds current and older names for the same category.
var categoryAliases = map[string][]string{
	"plans":   {"study_plan", "study-plan", "plan", "plans"},
	"papers":  {"worksheet", "worksheets", "papers"},
	"tests":   {"exam", "exams", "test", "tests"},
	"books":   {"book", "books"},
	"records": {"record", "records"},
}

func categoryKey(stored *string) string {
	if stored == nil {
		return ""
	}
	v := strings.ToLower(strings.TrimSpace(*stored))
	for key, aliases := range categoryAliases {
		for _, alias := range aliases {
			if alias == v {
				return key
			}
		}
	}
	return ""
}

func locked(f models.File) bool { return f.IsPremium || f.PremiumRequiresSubscription }

func fileItem(f models.File) FileItem {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(f.FileName), "."))
	if ext == "" {
		ext = strings.ToLower(strings.TrimPrefix(filepath.Ext(f.FilePath), "."))
	}
	if ext == "" {
		ext = strings.ToLower(strings.TrimPrefix(f.FileType, "."))
	}
	return FileItem{ID: f.ID, Name: f.FileName, Ext: ext, Mime: f.MimeType, Size: f.FileSize, Category: categoryKey(f.FileCategory), Locked: locked(f)}
}

func fileItems(files []models.File) []FileItem {
	items := make([]FileItem, 0, len(files))
	for _, f := range files {
		items = append(items, fileItem(f))
	}
	return items
}

func text(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func articleItem(a models.Article) ArticleItem {
	item := ArticleItem{ID: a.ID, Title: a.Title, Summary: text(a.MetaDescription), ClassID: text(a.GradeLevel),
		FileCount: len(a.Files), Categories: []string{}, Views: a.VisitCount, Date: a.PublishedAt}
	if item.Date == nil && !a.CreatedAt.IsZero() {
		item.Date = &a.CreatedAt
	}
	if a.Subject != nil {
		item.Subject = &Named{a.Subject.ID, a.Subject.SubjectName}
	}
	if a.Semester != nil {
		item.Semester = &Named{a.Semester.ID, a.Semester.SemesterName}
	}
	seen := map[string]bool{}
	for _, f := range a.Files {
		if key := categoryKey(f.FileCategory); key != "" && !seen[key] {
			seen[key] = true
			item.Categories = append(item.Categories, key)
		}
	}
	return item
}

func postItem(p models.Post) PostItem {
	item := PostItem{ID: p.ID, Kind: p.Kind, Title: p.Title, Summary: text(p.MetaDescription), Views: p.Views, Date: p.CreatedAt}
	if p.Image != nil {
		item.Image = assetURL(*p.Image)
	}
	if p.Category != nil {
		item.Category = &Named{p.Category.ID, p.Category.Name}
	}
	return item
}

func author(u *models.User) Author {
	if u == nil {
		return Author{Name: "مستخدم محذوف"}
	}
	return Author{ID: u.ID, Name: u.Name, Photo: photo(u)}
}

func photo(u *models.User) string {
	if u.ProfilePhotoPath == nil {
		return ""
	}
	return assetURL(*u.ProfilePhotoPath)
}

// assetURL returns an https address as it is, and a path under /storage for a
// file of ours, which the app resolves against the server it talks to.
func assetURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Host != "" {
		host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		if (host == "imanjo.com" || host == "api.imanjo.com") && strings.HasPrefix(u.Path, "/storage/") {
			return u.EscapedPath()
		}
		if u.Scheme == "https" || u.Scheme == "http" {
			return raw
		}
		return ""
	}
	if u.Scheme != "" {
		return ""
	}
	path := "/" + strings.TrimLeft(u.EscapedPath(), "/")
	if !strings.HasPrefix(path, "/storage/") {
		path = "/storage" + path
	}
	return path
}
