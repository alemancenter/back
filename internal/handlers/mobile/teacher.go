package mobile

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
)

// The teacher tools the app may ask for. Anything else is refused here, since
// the service quietly turns an unknown tool into an exam.
var teacherTools = map[string]bool{"exam": true, "answer_key": true, "worksheet": true, "remedial_plan": true, "content_analysis": true}

type Generation struct {
	ID    uint   `json:"id"`
	Tool  string `json:"tool"`
	Title string `json:"title"`
	Text  string `json:"text"`
	// Template is true when no AI model answered and a ready outline was used.
	Template bool   `json:"template"`
	Date     string `json:"date"`
}

func generation(id uint, tool, title, text, model, date string) Generation {
	return Generation{id, tool, title, text, strings.HasPrefix(model, "imanjo-template"), date}
}

// Teacher tells the member what their subscription holds. It carries no price
// and no way to pay: the stores do not allow that inside the app.
func (h *Handler) Teacher(c *fiber.Ctx) error {
	user := c.Locals("user").(*models.User)
	work, err := h.teachers.Workspace(user.ID)
	if err != nil {
		return fail(c, err)
	}
	out := fiber.Map{"active": work.Subscription != nil}
	if work.Subscription != nil {
		subjects := work.Subjects
		if subjects == nil {
			subjects = []string{}
		}
		out["ends_at"] = work.Subscription.EndsAt
		out["subjects"] = subjects
		out["downloads"] = fiber.Map{"used": work.Usage["downloads"], "limit": work.Limits["premium_downloads"]}
		out["generations"] = fiber.Map{"used": work.Usage["ai_generations"], "limit": work.Limits["ai_generations"]}
	}
	return utils.Success(c, "success", out)
}

// ActiveTeacher lets only a running subscription through.
func (h *Handler) ActiveTeacher() fiber.Handler {
	return func(c *fiber.Ctx) error {
		access, err := h.teachers.Access(c.Locals("user").(*models.User).ID)
		if err != nil {
			return fail(c, err)
		}
		if !access.HasActive || !access.Allowed["teacher.subscription.access"] {
			return utils.ForbiddenCode(c, "TEACHER_ONLY", "هذه الخدمة ضمن اشتراك المعلم")
		}
		// The shared download handler reads the country from the site's header.
		c.Request().Header.Set("X-Country-Code", database.CountryCode(country(c)))
		return c.Next()
	}
}

func (h *Handler) TeacherFiles(c *fiber.Ctx) error {
	p := page(c)
	rows, total, err := h.teachers.PremiumFiles(c.Locals("user").(*models.User).ID, country(c), "", query(c), p.PerPage, p.Offset)
	if err != nil {
		return fail(c, err)
	}
	items := make([]fiber.Map, 0, len(rows))
	for _, row := range rows {
		ext := strings.ToLower(strings.TrimPrefix(row.FileType, "."))
		if ext == "" {
			ext = strings.TrimPrefix(filepath.Ext(row.FileName), ".")
		}
		items = append(items, fiber.Map{"id": row.ID, "name": row.FileName, "ext": ext, "mime": row.MimeType, "size": row.FileSize, "category": "", "locked": false, "subject": row.SubjectName})
	}
	return utils.Paginated(c, "success", items, p.BuildMeta(total))
}

func (h *Handler) Generations(c *fiber.Ctx) error {
	p := page(c)
	rows, total, err := h.teachers.AIGenerations(c.Locals("user").(*models.User).ID, p.PerPage, p.Offset)
	if err != nil {
		return fail(c, err)
	}
	items := make([]Generation, 0, len(rows))
	for _, r := range rows {
		items = append(items, generation(r.ID, r.ToolType, r.Title, r.Output, r.Model, r.CreatedAt.Format(time.RFC3339)))
	}
	return utils.Paginated(c, "success", items, p.BuildMeta(total))
}

func (h *Handler) Generate(c *fiber.Ctx) error {
	user := c.Locals("user").(*models.User)
	var in struct {
		Tool    string `json:"tool"`
		Title   string `json:"title"`
		Notes   string `json:"notes"`
		Grade   string `json:"grade"`
		Subject string `json:"subject"`
	}
	if err := c.BodyParser(&in); err != nil || !teacherTools[in.Tool] {
		return utils.BadRequest(c, "بيانات غير مكتملة")
	}
	in.Title = strings.TrimSpace(in.Title)
	if n := utf8.RuneCountInString(in.Title); n < 3 || n > 150 || utf8.RuneCountInString(in.Notes) > 1500 || utf8.RuneCountInString(in.Grade) > 80 || utf8.RuneCountInString(in.Subject) > 80 {
		return utils.BadRequest(c, "اكتب عنوان الدرس من 3 أحرف إلى 150 حرفًا")
	}
	if signInLimit(c, "generate", itoa(int(user.ID)), 10, 10*time.Minute) {
		return tooMany(c, 10*time.Minute)
	}
	out, err := h.teachers.GenerateTeacherAI(user.ID, services.TeacherAIGenerateRequest{ToolType: in.Tool, Title: in.Title, Prompt: in.Notes, Grade: in.Grade, Subject: in.Subject})
	switch {
	case errors.Is(err, services.ErrTeacherDeviceLimit):
		return utils.ForbiddenCode(c, "TEACHER_LIMIT", "استعملت كل عمليات التوليد في اشتراكك")
	case errors.Is(err, services.ErrTeacherPlanNotFound):
		return utils.ForbiddenCode(c, "TEACHER_ONLY", "أضف موادك في صفحة المعلم على الموقع أولًا")
	case err != nil:
		return fail(c, err)
	}
	return utils.Created(c, "جاهز", generation(out.ID, out.ToolType, out.Title, out.Output, out.Model, out.CreatedAt))
}
