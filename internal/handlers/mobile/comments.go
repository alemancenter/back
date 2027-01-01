package mobile

import (
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// hideAfterReports sends a comment back to moderation once this many different
// members reported it, so it is hidden before an admin looks.
const hideAfterReports = 3

var commentTypes = map[string]string{"article": "App\\Models\\Article", "post": "App\\Models\\Post"}

func me(c *fiber.Ctx) *models.User {
	u, _ := c.Locals("user").(*models.User)
	return u
}

func (h *Handler) target(c *fiber.Ctx, kind string, id uint64) (string, bool) {
	stored, ok := commentTypes[kind]
	if !ok || id == 0 {
		return "", false
	}
	var n int64
	if kind == "article" {
		articles(h.db(c)).Where("id = ?", id).Count(&n)
	} else {
		posts(h.db(c)).Where("id = ?", id).Count(&n)
	}
	return stored, n == 1
}

func (h *Handler) comments(c *fiber.Ctx) *gorm.DB {
	return h.db(c).Model(&models.Comment{}).Where("`database` = ?", database.CountryCode(country(c)))
}

func (h *Handler) Comments(c *fiber.Ctx) error {
	id, _ := strconv.ParseUint(c.Query("id"), 10, 32)
	stored, ok := h.target(c, c.Query("type"), id)
	if !ok {
		return utils.NotFound(c)
	}
	q := h.comments(c).Where("commentable_type = ? AND commentable_id = ?", stored, id)
	viewer := me(c)
	if viewer == nil {
		q = q.Where("status = ?", models.CommentStatusApproved)
	} else {
		q = q.Where("status = ? OR (status = ? AND user_id = ?)", models.CommentStatusApproved, models.CommentStatusPending, viewer.ID)
		var blocked []uint
		if err := database.DB().Model(&models.UserBlock{}).Where("user_id = ?", viewer.ID).Pluck("blocked_id", &blocked).Error; err != nil {
			return fail(c, err)
		}
		if len(blocked) > 0 {
			q = q.Where("user_id NOT IN ?", blocked)
		}
	}
	p := page(c)
	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return fail(c, err)
	}
	var rows []models.Comment
	if err := q.Order("created_at DESC, id DESC").Limit(p.PerPage).Offset(p.Offset).Find(&rows).Error; err != nil {
		return fail(c, err)
	}
	ids := make([]uint, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.UserID)
	}
	people := map[uint]*models.User{}
	if len(ids) > 0 {
		var users []models.User
		if err := database.DB().Select("id", "name", "profile_photo_path").Where("id IN ?", ids).Find(&users).Error; err != nil {
			return fail(c, err)
		}
		for i := range users {
			people[users[i].ID] = &users[i]
		}
	}
	items := make([]CommentItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, CommentItem{ID: row.ID, Body: row.Body, Author: author(people[row.UserID]),
			Mine: viewer != nil && viewer.ID == row.UserID, Pending: row.Status == models.CommentStatusPending, Date: row.CreatedAt})
	}
	return utils.Paginated(c, "success", items, p.BuildMeta(total))
}

func (h *Handler) CreateComment(c *fiber.Ctx) error {
	var req struct {
		Type string `json:"type"`
		ID   uint64 `json:"id"`
		Body string `json:"body"`
	}
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}
	body := utils.SanitizeInput(req.Body)
	if n := len([]rune(body)); n < 2 || n > 2000 {
		return utils.BadRequest(c, "اكتب تعليقًا من حرفين إلى 2000 حرف")
	}
	stored, ok := h.target(c, req.Type, req.ID)
	if !ok {
		return utils.NotFound(c)
	}
	user := me(c)
	if signInLimit(c, "comment", strconv.Itoa(int(user.ID)), 10, 10*time.Minute) {
		return tooMany(c, 10*time.Minute)
	}
	row := models.Comment{Body: body, UserID: user.ID, CommentableID: uint(req.ID), CommentableType: stored,
		Database: database.CountryCode(country(c)), Status: models.CommentStatusPending}
	if err := h.db(c).Create(&row).Error; err != nil {
		return fail(c, err)
	}
	return utils.Created(c, "وصل تعليقك، وسيظهر للجميع بعد المراجعة", CommentItem{ID: row.ID, Body: row.Body, Author: author(user), Mine: true, Pending: true, Date: row.CreatedAt})
}

func (h *Handler) DeleteComment(c *fiber.Ctx) error {
	id, ok := param(c, "id")
	if !ok {
		return utils.NotFound(c)
	}
	db := h.db(c)
	res := db.Where("id = ? AND user_id = ? AND `database` = ?", id, me(c).ID, database.CountryCode(country(c))).Delete(&models.Comment{})
	if res.Error != nil {
		return fail(c, res.Error)
	}
	if res.RowsAffected == 0 {
		return utils.NotFound(c)
	}
	_ = db.Where("comment_id = ?", id).Delete(&models.Reaction{}).Error
	return utils.Success(c, "حُذف تعليقك", nil)
}

var reportReasons = map[string]bool{"abuse": true, "spam": true, "personal": true, "other": true}

func (h *Handler) ReportComment(c *fiber.Ctx) error {
	id, ok := param(c, "id")
	var req struct {
		Reason string `json:"reason"`
	}
	if err := c.BodyParser(&req); err != nil || !reportReasons[req.Reason] || !ok {
		return utils.BadRequest(c, "اختر سبب البلاغ")
	}
	user := me(c)
	if signInLimit(c, "report", strconv.Itoa(int(user.ID)), 20, 10*time.Minute) {
		return tooMany(c, 10*time.Minute)
	}
	var comment models.Comment
	if err := h.comments(c).Where("status = ?", models.CommentStatusApproved).First(&comment, id).Error; err != nil {
		return fail(c, err)
	}
	if comment.UserID == user.ID {
		return utils.BadRequest(c, "لا يمكنك الإبلاغ عن تعليقك")
	}
	code := database.CountryCode(country(c))
	main := database.DB()
	report := models.CommentReport{Country: code, CommentID: id, ReporterID: user.ID, Reason: req.Reason}
	if err := main.Clauses(clause.OnConflict{DoNothing: true}).Create(&report).Error; err != nil {
		return fail(c, err)
	}
	var n int64
	if err := main.Model(&models.CommentReport{}).Where("country = ? AND comment_id = ?", code, id).Count(&n).Error; err == nil && n >= hideAfterReports {
		h.comments(c).Where("id = ?", id).Update("status", models.CommentStatusPending)
	}
	return utils.Success(c, "شكرًا لك، وصل بلاغك وسنراجعه", nil)
}

func (h *Handler) Block(c *fiber.Ctx) error {
	id, ok := param(c, "id")
	if !ok || id == me(c).ID {
		return utils.BadRequest(c, "لا يمكن حظر هذا الحساب")
	}
	if _, err := h.users.FindByID(uint64(id)); err != nil {
		return utils.NotFound(c)
	}
	if err := database.DB().Clauses(clause.OnConflict{DoNothing: true}).Create(&models.UserBlock{UserID: me(c).ID, BlockedID: id}).Error; err != nil {
		return fail(c, err)
	}
	return utils.Success(c, "لن ترى تعليقات هذا المستخدم", nil)
}

func (h *Handler) Unblock(c *fiber.Ctx) error {
	id, _ := param(c, "id")
	if err := database.DB().Where("user_id = ? AND blocked_id = ?", me(c).ID, id).Delete(&models.UserBlock{}).Error; err != nil {
		return fail(c, err)
	}
	return utils.Success(c, "أُلغي الحظر", nil)
}

func (h *Handler) Blocks(c *fiber.Ctx) error {
	var users []models.User
	err := database.DB().Select("users.id", "users.name", "users.profile_photo_path").
		Joins("JOIN user_blocks ON user_blocks.blocked_id = users.id AND user_blocks.user_id = ?", me(c).ID).Order("users.name").Find(&users).Error
	if err != nil {
		return fail(c, err)
	}
	items := make([]Author, 0, len(users))
	for i := range users {
		items = append(items, author(&users[i]))
	}
	return utils.Success(c, "success", items)
}

func clean(s string) string { return strings.Join(strings.Fields(utils.SanitizeInput(s)), " ") }
