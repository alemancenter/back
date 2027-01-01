package mobile

import (
	"errors"
	"fmt"
	"mime"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
	"gorm.io/gorm"
)

const maxPerPage = 30

func page(c *fiber.Ctx) utils.Pagination {
	p := utils.GetPagination(c)
	if p.PerPage > maxPerPage {
		p.PerPage = maxPerPage
		p.Offset = (p.Page - 1) * p.PerPage
	}
	return p
}

func param(c *fiber.Ctx, name string) (uint, bool) {
	id, err := strconv.ParseUint(c.Params(name), 10, 32)
	return uint(id), err == nil && id > 0
}

func (h *Handler) db(c *fiber.Ctx) *gorm.DB { return database.DBForCountry(country(c)) }

func fail(c *fiber.Ctx, err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return utils.NotFound(c)
	}
	return utils.InternalError(c)
}

// CountryReady answers 503 when the selected country's database is down.
func CountryReady() fiber.Handler {
	return func(c *fiber.Ctx) error {
		if database.DBForCountry(country(c)).Error != nil {
			return c.Status(503).JSON(utils.APIResponse{Message: "محتوى هذه الدولة غير متاح مؤقتًا", Code: "COUNTRY_UNAVAILABLE"})
		}
		return c.Next()
	}
}

// Lists never load the article body.
var articleColumns = []string{"id", "title", "grade_level", "subject_id", "semester_id", "meta_description", "status", "visit_count", "published_at", "created_at"}
var postColumns = []string{"id", "kind", "category_id", "title", "image", "meta_description", "views", "created_at"}

func articles(db *gorm.DB) *gorm.DB {
	return db.Model(&models.Article{}).Where("status = ?", 1)
}

func articleList(q *gorm.DB) ([]ArticleItem, error) {
	var rows []models.Article
	err := q.Select(articleColumns).Preload("Subject").Preload("Semester").Preload("Files").Order("created_at DESC, id DESC").Find(&rows).Error
	items := make([]ArticleItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, articleItem(row))
	}
	return items, err
}

func posts(db *gorm.DB) *gorm.DB { return db.Model(&models.Post{}).Where("is_active = ?", true) }

func ofKind(kind string) func(*gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB { return db.Where("kind = ?", kind) }
}

func postList(q *gorm.DB) ([]PostItem, error) {
	var rows []models.Post
	err := q.Select(postColumns).Preload("Category").Order("created_at DESC, id DESC").Find(&rows).Error
	items := make([]PostItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, postItem(row))
	}
	return items, err
}

func (h *Handler) subjects(db *gorm.DB, classID uint) ([]SubjectItem, error) {
	var rows []models.Subject
	if err := db.Where("grade_level = ?", classID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var counts []struct {
		SubjectID uint
		N         int64
	}
	if err := articles(db).Select("subject_id, COUNT(*) AS n").Where("grade_level = ? AND subject_id IS NOT NULL", fmt.Sprint(classID)).Group("subject_id").Scan(&counts).Error; err != nil {
		return nil, err
	}
	byID := map[uint]int64{}
	for _, row := range counts {
		byID[row.SubjectID] = row.N
	}
	items := make([]SubjectItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, SubjectItem{Named{row.ID, row.SubjectName}, byID[row.ID]})
	}
	return items, nil
}

func upcoming(db *gorm.DB, limit int) ([]EventItem, error) {
	var rows []models.Event
	err := db.Where("event_date >= ?", time.Now().UTC().Truncate(24*time.Hour)).Order("event_date").Limit(limit).Find(&rows).Error
	items := make([]EventItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, EventItem{row.ID, row.Title, text(row.Description), row.EventDate})
	}
	return items, err
}

func (h *Handler) Home(c *fiber.Ctx) error {
	db := h.db(c)
	classID, _ := strconv.ParseUint(c.Query("class_id"), 10, 32)

	out := fiber.Map{"subjects": []SubjectItem{}}
	latest := articles(db)
	if classID > 0 {
		subjects, err := h.subjects(db, uint(classID))
		if err != nil {
			return fail(c, err)
		}
		out["subjects"] = subjects
		latest = latest.Where("grade_level = ?", fmt.Sprint(classID))
	}
	var err error
	if out["articles"], err = articleList(latest.Limit(8)); err != nil {
		return fail(c, err)
	}
	top := bankFiles(db)
	if classID > 0 {
		top = top.Where("articles.grade_level = ?", fmt.Sprint(classID))
	}
	if out["top"], err = bankList(top.Limit(5), byDownloads); err != nil {
		return fail(c, err)
	}
	if out["news"], err = postList(posts(db).Scopes(ofKind(models.PostKindNews)).Limit(4)); err != nil {
		return fail(c, err)
	}
	if out["posts"], err = postList(posts(db).Scopes(ofKind(models.PostKindPost)).Limit(6)); err != nil {
		return fail(c, err)
	}
	if out["events"], err = upcoming(db, 3); err != nil {
		return fail(c, err)
	}
	return utils.Success(c, "success", out)
}

func (h *Handler) Classes(c *fiber.Ctx) error {
	var rows []models.SchoolClass
	if err := h.db(c).Order("grade_level, id").Find(&rows).Error; err != nil {
		return fail(c, err)
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, row := range rows {
		items = append(items, fiber.Map{"id": row.ID, "name": row.GradeName, "level": row.GradeLevel})
	}
	return utils.Success(c, "success", items)
}

func (h *Handler) Class(c *fiber.Ctx) error {
	id, ok := param(c, "id")
	if !ok {
		return utils.NotFound(c)
	}
	db := h.db(c)
	var class models.SchoolClass
	if err := db.First(&class, id).Error; err != nil {
		return fail(c, err)
	}
	subjects, err := h.subjects(db, id)
	if err != nil {
		return fail(c, err)
	}
	var rows []models.Semester
	if err := db.Where("grade_level = ?", id).Order("id").Find(&rows).Error; err != nil {
		return fail(c, err)
	}
	semesters := make([]Named, 0, len(rows))
	for _, row := range rows {
		semesters = append(semesters, Named{row.ID, row.SemesterName})
	}
	return utils.Success(c, "success", fiber.Map{"id": class.ID, "name": class.GradeName, "subjects": subjects, "semesters": semesters})
}

// like escapes the wildcards a reader types.
func like(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
}

func query(c *fiber.Ctx) string {
	q := []rune(strings.TrimSpace(c.Query("q")))
	if len(q) > 80 {
		q = q[:80]
	}
	return string(q)
}

func (h *Handler) Articles(c *fiber.Ctx) error {
	q := articles(h.db(c))
	for _, f := range [][2]string{{"class_id", "grade_level"}, {"subject_id", "subject_id"}, {"semester_id", "semester_id"}} {
		if v := c.Query(f[0]); v != "" {
			id, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return utils.BadRequest(c, "معرف غير صحيح")
			}
			q = q.Where(f[1]+" = ?", fmt.Sprint(id))
		}
	}
	if v := c.Query("category"); v != "" {
		aliases, ok := categoryAliases[v]
		if !ok {
			return utils.BadRequest(c, "تصنيف غير معروف")
		}
		q = q.Where("EXISTS (SELECT 1 FROM files WHERE files.article_id = articles.id AND files.file_category IN ?)", aliases)
	}
	if v := query(c); v != "" {
		q = q.Where("title LIKE ?", like(v))
	}
	p := page(c)
	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return fail(c, err)
	}
	items, err := articleList(q.Limit(p.PerPage).Offset(p.Offset))
	if err != nil {
		return fail(c, err)
	}
	return utils.Paginated(c, "success", items, p.BuildMeta(total))
}

func (h *Handler) siteURL(c *fiber.Ctx, path string, id uint) string {
	return fmt.Sprintf("https://imanjo.com/%s/%s/%d", database.CountryCode(country(c)), path, id)
}

func (h *Handler) Article(c *fiber.Ctx) error {
	id, ok := param(c, "id")
	if !ok {
		return utils.NotFound(c)
	}
	var row models.Article
	if err := articles(h.db(c)).Preload("Subject").Preload("Semester").Preload("Files").First(&row, id).Error; err != nil {
		return fail(c, err)
	}
	return utils.Success(c, "success", ArticlePage{ArticleItem: articleItem(row), Blocks: Blocks(row.Content), Files: fileItems(row.Files), URL: h.siteURL(c, "lesson/articles", id)})
}

func (h *Handler) Categories(c *fiber.Ctx) error {
	var rows []models.Category
	if err := h.db(c).Where("is_active = ?", true).Order("id").Find(&rows).Error; err != nil {
		return fail(c, err)
	}
	items := make([]Named, 0, len(rows))
	for _, row := range rows {
		items = append(items, Named{row.ID, row.Name})
	}
	return utils.Success(c, "success", items)
}

func (h *Handler) Posts(c *fiber.Ctx) error {
	// As on the site, news stays out of the posts unless it is asked for.
	kind := models.PostKindPost
	if c.Query("kind") == models.PostKindNews {
		kind = models.PostKindNews
	}
	q := posts(h.db(c)).Scopes(ofKind(kind))
	if v := c.Query("category_id"); v != "" {
		id, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			return utils.BadRequest(c, "معرف غير صحيح")
		}
		q = q.Where("category_id = ?", id)
	}
	if v := query(c); v != "" {
		q = q.Where("title LIKE ?", like(v))
	}
	p := page(c)
	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return fail(c, err)
	}
	items, err := postList(q.Limit(p.PerPage).Offset(p.Offset))
	if err != nil {
		return fail(c, err)
	}
	return utils.Paginated(c, "success", items, p.BuildMeta(total))
}

func (h *Handler) Post(c *fiber.Ctx) error {
	id, ok := param(c, "id")
	if !ok {
		return utils.NotFound(c)
	}
	var row models.Post
	if err := posts(h.db(c)).Preload("Category").Preload("Files").First(&row, id).Error; err != nil {
		return fail(c, err)
	}
	section := "posts"
	if row.Kind == models.PostKindNews {
		section = "news"
	}
	out := PostPage{PostItem: postItem(row), Blocks: Blocks(row.Content), Files: fileItems(row.Files), URL: h.siteURL(c, section, id)}
	if row.AuthorID != nil {
		// Members live in the primary database only.
		if u, err := h.users.FindByID(uint64(*row.AuthorID)); err == nil {
			a := author(u)
			out.Author = &a
		}
	}
	return utils.Success(c, "success", out)
}

func (h *Handler) Events(c *fiber.Ctx) error {
	items, err := upcoming(h.db(c), 100)
	if err != nil {
		return fail(c, err)
	}
	return utils.Success(c, "success", items)
}

// Download sends a public file. No account is needed: that is the owner's
// decision for the app, whatever require_login_for_download says for the site.
func (h *Handler) Download(c *fiber.Ctx) error {
	id, ok := param(c, "id")
	if !ok {
		return utils.NotFound(c)
	}
	installation, _ := c.Locals("installation").(string)
	if limited("dl:"+installation, 60, 10*time.Minute, false) {
		return tooMany(c, 10*time.Minute)
	}
	db := h.db(c)
	var file models.File
	if err := db.First(&file, id).Error; err != nil {
		return fail(c, err)
	}
	if locked(file) {
		return utils.ForbiddenCode(c, "TEACHER_ONLY", "هذا الملف ضمن اشتراك المعلم")
	}
	// A file of a draft or hidden page is not public.
	var n int64
	if file.ArticleID != nil {
		articles(db).Where("id = ?", *file.ArticleID).Count(&n)
	} else if file.PostID != nil {
		posts(db).Where("id = ?", *file.PostID).Count(&n)
	}
	if n == 0 {
		return utils.NotFound(c)
	}
	path, err := h.files.SafeGetAbsPath(file.FilePath)
	if err != nil {
		return utils.NotFound(c)
	}
	if c.Get("Range") == "" {
		cid, fid := country(c), uint64(id)
		go func() { _ = services.IncrementFileDownload(cid, fid) }()
	}
	if err := c.SendFile(path); err != nil {
		return utils.NotFound(c, "الملف غير موجود على الخادم")
	}
	c.Set("Content-Type", file.MimeType)
	c.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.FileName}))
	return nil
}
