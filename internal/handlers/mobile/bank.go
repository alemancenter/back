package mobile

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/utils"
	"gorm.io/gorm"
)

// BankFile is one file with enough about its lesson to be found and downloaded
// straight from a list.
type BankFile struct {
	FileItem
	Title     string `json:"title"`
	ArticleID uint   `json:"article_id"`
	ClassName string `json:"class_name,omitempty"`
	Subject   *Named `json:"subject,omitempty"`
	Downloads int    `json:"downloads"`
}

// bankKind is a drawer of the file bank. Monthly and final exams share one
// stored category, so the title tells them apart.
type bankKind struct {
	category string
	words    []string
}

var bankKinds = map[string]bankKind{
	"plans": {category: "plans"}, "papers": {category: "papers"}, "tests": {category: "tests"}, "books": {category: "books"}, "records": {category: "records"},
	"monthly": {"tests", []string{"شهر"}}, "final": {"tests", []string{"نهائي", "نهاية"}},
	"guides": {"", []string{"دليل المعلم", "أدلة المعلم"}},
}

func (k bankKind) where() (string, []any) {
	parts, args := []string{}, []any{}
	if k.category != "" {
		parts, args = append(parts, "files.file_category IN ?"), append(args, categoryAliases[k.category])
	}
	if len(k.words) > 0 {
		or := []string{}
		for _, w := range k.words {
			or, args = append(or, "articles.title LIKE ?"), append(args, like(w))
		}
		parts = append(parts, "("+strings.Join(or, " OR ")+")")
	}
	return strings.Join(parts, " AND "), args
}

// bankFiles are the files of published lessons.
func bankFiles(db *gorm.DB) *gorm.DB {
	return db.Model(&models.File{}).Joins("JOIN articles ON articles.id = files.article_id AND articles.status = ?", 1)
}

func bankList(q *gorm.DB, order string) ([]BankFile, error) {
	var rows []models.File
	err := q.Select("files.*").Preload("Article", func(db *gorm.DB) *gorm.DB { return db.Select("id", "title", "grade_level", "subject_id") }).
		Preload("Article.Subject").Order(order).Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return []BankFile{}, err
	}
	var classes []models.SchoolClass
	names := map[string]string{}
	if err := q.Session(&gorm.Session{NewDB: true}).Find(&classes).Error; err != nil {
		return nil, err
	}
	for _, class := range classes {
		names[fmt.Sprint(class.ID)] = class.GradeName
	}
	items := make([]BankFile, 0, len(rows))
	for _, row := range rows {
		item := BankFile{FileItem: fileItem(row), Downloads: row.DownloadCount}
		if a := row.Article; a != nil {
			item.Title, item.ArticleID, item.ClassName = a.Title, a.ID, names[text(a.GradeLevel)]
			if a.Subject != nil {
				item.Subject = &Named{a.Subject.ID, a.Subject.SubjectName}
			}
		}
		items = append(items, item)
	}
	return items, nil
}

const (
	byDownloads = "files.download_count DESC, files.id DESC"
	byDate      = "files.created_at DESC, files.id DESC"
)

type bankCounts struct {
	at    time.Time
	total int64
	kinds map[string]int64
}

var (
	bankCache   = map[database.CountryID]bankCounts{}
	bankCacheMu sync.Mutex
)

// counts reads every file title, so the result is kept for ten minutes.
func counts(id database.CountryID, db *gorm.DB) (bankCounts, error) {
	bankCacheMu.Lock()
	defer bankCacheMu.Unlock()
	if c, ok := bankCache[id]; ok && time.Since(c.at) < 10*time.Minute {
		return c, nil
	}
	c := bankCounts{at: time.Now(), kinds: map[string]int64{}}
	if err := bankFiles(db).Count(&c.total).Error; err != nil {
		return c, err
	}
	for key, kind := range bankKinds {
		where, args := kind.where()
		var n int64
		if err := bankFiles(db).Where(where, args...).Count(&n).Error; err != nil {
			return c, err
		}
		c.kinds[key] = n
	}
	bankCache[id] = c
	return c, nil
}

// Bank answers how many files there are of each kind, and the most downloaded.
func (h *Handler) Bank(c *fiber.Ctx) error {
	n, err := counts(country(c), h.db(c))
	if err != nil {
		return fail(c, err)
	}
	top, err := bankList(bankFiles(h.db(c)).Limit(10), byDownloads)
	if err != nil {
		return fail(c, err)
	}
	return utils.Success(c, "success", fiber.Map{"total": n.total, "kinds": n.kinds, "top": top})
}

// Files searches the bank.
func (h *Handler) Files(c *fiber.Ctx) error {
	q := bankFiles(h.db(c))
	for _, f := range [][2]string{{"class_id", "grade_level"}, {"subject_id", "subject_id"}, {"semester_id", "semester_id"}} {
		if v := c.Query(f[0]); v != "" {
			id, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return utils.BadRequest(c, "معرف غير صحيح")
			}
			q = q.Where("articles."+f[1]+" = ?", fmt.Sprint(id))
		}
	}
	if v := c.Query("kind"); v != "" {
		kind, ok := bankKinds[v]
		if !ok {
			return utils.BadRequest(c, "تصنيف غير معروف")
		}
		where, args := kind.where()
		q = q.Where(where, args...)
	}
	// Each word may stand anywhere: "رياضيات عاشر" finds "... الرياضيات - الصف العاشر".
	for i, word := range strings.Fields(query(c)) {
		if i == 6 {
			break
		}
		q = q.Where("(articles.title LIKE ? OR files.file_name LIKE ?)", like(word), like(word))
	}
	order := byDate
	if c.Query("sort") == "downloads" {
		order = byDownloads
	}
	p := page(c)
	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return fail(c, err)
	}
	items, err := bankList(q.Limit(p.PerPage).Offset(p.Offset), order)
	if err != nil {
		return fail(c, err)
	}
	return utils.Paginated(c, "success", items, p.BuildMeta(total))
}
