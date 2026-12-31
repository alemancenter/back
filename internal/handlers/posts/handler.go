package posts

import (
	"fmt"
	"mime"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/contentquality"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/repositories"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
	"github.com/imanjo/fiber-api/pkg/logger"
	"go.uber.org/zap"
)

// postWithQuality embeds the saved post so its fields marshal flat as before, and adds
// the editor-facing SEO/quality readout (see contentquality.ContentQualitySignal) so
// gaps are visible in the save response itself, not only in a later audit scan.
type postWithQuality struct {
	*models.Post
	QualitySignal contentquality.ContentQualitySignal `json:"quality_signal"`
}

var adminRoleNames = []string{"admin", "super_admin", "super-admin", "manager", "administrator", "root"}

func isAdminUser(user *models.User) bool {
	if user == nil {
		return false
	}
	if user.ID == 1 {
		return true
	}
	for _, role := range user.Roles {
		for _, name := range adminRoleNames {
			if strings.EqualFold(role.Name, name) {
				return true
			}
		}
	}
	return false
}

// userMessageError is implemented by save-time content-policy errors
// (services.DuplicateContentError, services.ThinContentError) that carry an
// editor-facing Arabic explanation, so the dashboard shows the specific reason a
// save was refused instead of a generic failure message.
type userMessageError interface{ UserMessage() string }

// Handler contains posts route handlers
type Handler struct {
	svc          services.PostService
	notification services.NotificationService
	fileSvc      *services.FileService
}

// New creates a new posts Handler
func New(svc services.PostService, notification ...services.NotificationService) *Handler {
	h := &Handler{svc: svc}
	if len(notification) > 0 {
		h.notification = notification[0]
	}
	return h
}

// NewWithFileService creates a posts Handler with the shared FileService.
// The shared service keeps attachment-record mutations synchronized with sitemap generation.
func NewWithFileService(
	svc services.PostService,
	notification services.NotificationService,
	fileSvc *services.FileService,
) *Handler {
	h := New(svc, notification)
	h.fileSvc = fileSvc
	return h
}

// kindFilter reads ?kind=post|news|all. Without it only posts are listed, so
// news never slips into the pages that existed before it.
func kindFilter(c *fiber.Ctx) string {
	switch c.Query("kind") {
	case "all":
		return ""
	case models.PostKindNews:
		return models.PostKindNews
	default:
		return models.PostKindPost
	}
}

// List returns a paginated list of published posts
// @Summary List Public Posts
// @Description Returns a paginated list of active/published posts
// @Tags Posts
// @Produce json
// @Param X-Country-Id header string false "Country ID"
// @Param category_id query int false "Filter by category ID"
// @Param search query string false "Search query"
// @Param featured query string false "Filter by featured status (1 or 0)"
// @Param page query int false "Page number"
// @Param limit query int false "Items per page"
// @Success 200 {object} utils.APIResponse{data=[]models.Post}
// @Failure 500 {object} utils.APIResponse
// @Router /posts [get]
func (h *Handler) List(c *fiber.Ctx) error {
	countryID, _ := c.Locals("country_id").(database.CountryID)
	pag := utils.GetPagination(c)

	var catID *uint
	if cidStr := c.Query("category_id"); cidStr != "" {
		if id, err := strconv.ParseUint(cidStr, 10, 64); err == nil {
			parsedID := uint(id)
			catID = &parsedID
		}
	}

	activeOnly := true
	filter := &models.PostFilter{
		CategoryID: catID,
		Search:     c.Query("search"),
		Featured:   c.Query("featured"),
		Kind:       kindFilter(c),
		IsActive:   &activeOnly,
	}

	postList, total, err := h.svc.List(countryID, filter, pag.PerPage, pag.Offset)
	if err != nil {
		return utils.InternalError(c)
	}

	return utils.Paginated(c, "success", newDashboardPostResponses(postList), pag.BuildMeta(total))
}

// Show returns a single post
// @Summary Get Post
// @Description Get a single active post by ID
// @Tags Posts
// @Produce json
// @Param X-Country-Id header string false "Country ID"
// @Param id path int true "Post ID"
// @Success 200 {object} utils.APIResponse{data=models.Post}
// @Failure 400 {object} utils.APIResponse
// @Failure 404 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /posts/{id} [get]
func (h *Handler) Show(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	countryID, _ := c.Locals("country_id").(database.CountryID)

	post, err := h.svc.GetByID(countryID, id)
	if err != nil {
		if err == services.ErrNotFound {
			return utils.NotFound(c)
		}
		return utils.InternalError(c)
	}

	if !post.IsActive {
		return utils.NotFound(c)
	}

	go h.svc.IncrementView(countryID, uint64(post.ID))

	return utils.Success(c, "success", post)
}

// IncrementView increments the post view count
// @Summary Increment View Count
// @Description Increment the view counter for a specific post
// @Tags Posts
// @Produce json
// @Param X-Country-Id header string false "Country ID"
// @Param id path int true "Post ID"
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /posts/{id}/increment-view [post]
func (h *Handler) IncrementView(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	countryID, _ := c.Locals("country_id").(database.CountryID)

	if err := h.svc.IncrementView(countryID, id); err != nil {
		return utils.InternalError(c)
	}

	return utils.Success(c, "success", nil)
}

// DashboardCreate creates a new post
// @Summary Create Post
// @Description Create a new post from the dashboard
// @Tags Posts
// @Accept json
// @Accept mpfd
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param X-Country-Id header string false "Country ID"
// @Param request body services.CreatePostRequest true "Post data"
// @Success 201 {object} utils.APIResponse{data=models.Post}
// @Failure 400 {object} utils.APIResponse

type dashboardPostResponse struct {
	models.Post
	ViewsCount int `json:"views_count"`
	ViewCount  int `json:"view_count"`
}

func newDashboardPostResponse(post models.Post) dashboardPostResponse {
	views := post.Views
	if views < 0 {
		views = 0
	}
	return dashboardPostResponse{
		Post:       post,
		ViewsCount: views,
		ViewCount:  views,
	}
}

func newDashboardPostResponses(posts []models.Post) []dashboardPostResponse {
	items := make([]dashboardPostResponse, 0, len(posts))
	for _, post := range posts {
		items = append(items, newDashboardPostResponse(post))
	}
	return items
}

// @Failure 422 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// DashboardList returns all posts for admins (including drafts/inactive).
// @Router /dashboard/posts [get]
func (h *Handler) DashboardList(c *fiber.Ctx) error {
	countryID, _ := c.Locals("country_id").(database.CountryID)
	pag := utils.GetPagination(c)

	var catID *uint
	if cidStr := c.Query("category_id"); cidStr != "" {
		if id, err := strconv.ParseUint(cidStr, 10, 64); err == nil {
			parsedID := uint(id)
			catID = &parsedID
		}
	}

	// Admins can pass is_active=0 to see drafts; omitting the param returns all posts.
	filter := &models.PostFilter{
		CategoryID: catID,
		Search:     c.Query("search"),
		Featured:   c.Query("featured"),
		Kind:       kindFilter(c),
	}
	if raw := c.Query("is_active"); raw == "1" {
		t := true
		filter.IsActive = &t
	} else if raw == "0" {
		f := false
		filter.IsActive = &f
	}

	postList, total, err := h.svc.List(countryID, filter, pag.PerPage, pag.Offset)
	if err != nil {
		return utils.InternalError(c)
	}

	return utils.Paginated(c, "success", newDashboardPostResponses(postList), pag.BuildMeta(total))
}

// DashboardShow returns a single post (including drafts/inactive) for the admin
// edit form, with all fields and without incrementing the view counter.
// @Router /dashboard/posts/{id} [get]
func (h *Handler) DashboardShow(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	countryID, _ := c.Locals("country_id").(database.CountryID)

	post, err := h.svc.GetByID(countryID, id)
	if err != nil {
		if err == services.ErrNotFound {
			return utils.NotFound(c)
		}
		return utils.InternalError(c)
	}

	return utils.Success(c, "success", newDashboardPostResponse(*post))
}

// @Router /dashboard/posts [post]
func (h *Handler) DashboardCreate(c *fiber.Ctx) error {
	var req services.CreatePostRequest
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}

	if errs := utils.Validate(req); errs != nil {
		return utils.ValidationError(c, errs)
	}

	countryID, _ := c.Locals("country_id").(database.CountryID)
	countryCode, _ := c.Locals("country_code").(string)
	user, _ := c.Locals("user").(*models.User)

	var userID *uint
	if user != nil {
		userID = &user.ID
	}

	// Handle image upload
	var imagePath string
	if img, err := c.FormFile("image"); err == nil {
		fileRepo := repositories.NewFileRepository()
		fileSvc := services.NewFileService(fileRepo)
		uploaded, err := fileSvc.UploadImage(img, "posts")
		if err == nil {
			imagePath = uploaded.Path
		}
	}

	post, qualitySignal, err := h.svc.Create(countryID, countryCode, userID, &req, imagePath)
	if err != nil {
		if umErr, ok := err.(userMessageError); ok {
			return utils.BadRequest(c, umErr.UserMessage())
		}
		return utils.InternalError(c, "فشل إنشاء المنشور")
	}

	// Handle attachments
	if form, err := c.MultipartForm(); err == nil {
		files := form.File["attachments[]"]
		files = append(files, form.File["attachments"]...)
		if len(files) > 0 {
			fileSvc := h.fileSvc
			if fileSvc == nil {
				fileSvc = services.NewFileService(
					repositories.NewFileRepository(),
				)
			}
			postID := post.ID
			fileCategory := "post_attachment"
			for _, file := range files {
				uploaded, uploadErr := fileSvc.UploadDocument(file, "posts/attachments")
				if uploadErr != nil {
					uploaded, uploadErr = fileSvc.UploadImage(file, "posts/attachments")
				}
				if uploadErr != nil {
					logger.Warn("post attachment upload failed",
						zap.String("filename", file.Filename),
						zap.Error(uploadErr),
					)
					continue
				}
				if _, recErr := fileSvc.CreateRecord(countryID, uploaded, nil, &postID, nil, &fileCategory); recErr != nil {
					logger.Warn("post attachment record creation failed",
						zap.String("path", uploaded.Path),
						zap.Error(recErr),
					)
				}
			}
		}
	}

	if h.notification != nil {
		includeIDs := []uint{}
		if userID != nil {
			includeIDs = append(includeIDs, *userID)
		}
		label, _ := kindLabels(post.Kind)
		go func() {
			_ = h.notification.NotifyUsersWithPermissions(
				"App\\Notifications\\PostCreated",
				fmt.Sprintf("%s جديد: %s", label, post.Title),
				fmt.Sprintf("تم إنشاء %s جديد بعنوان \"%s\"", label, post.Title),
				models.PostPath(database.CountryCode(countryID), post.Kind, post.ID),
				[]string{"manage posts", "manage notifications"},
				includeIDs...,
			)
		}()
	}

	return utils.Created(c, "تم إنشاء المنشور بنجاح", postWithQuality{Post: post, QualitySignal: qualitySignal})
}

// DashboardUpdate updates a post
// @Summary Update Post
// @Description Update an existing post from the dashboard
// @Tags Posts
// @Accept json
// @Accept mpfd
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param X-Country-Id header string false "Country ID"
// @Param id path int true "Post ID"
// @Param request body services.UpdatePostRequest true "Post data"
// @Success 200 {object} utils.APIResponse{data=models.Post}
// @Failure 400 {object} utils.APIResponse
// @Failure 403 {object} utils.APIResponse
// @Failure 404 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/posts/{id} [put]
func (h *Handler) DashboardUpdate(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	countryID, _ := c.Locals("country_id").(database.CountryID)
	caller, _ := c.Locals("user").(*models.User)

	var req services.UpdatePostRequest
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}

	callerID := uint(0)
	if caller != nil {
		callerID = caller.ID
	}

	// Handle new_image upload if present
	if img, err := c.FormFile("new_image"); err == nil {
		fileRepo := repositories.NewFileRepository()
		fileSvc := services.NewFileService(fileRepo)
		uploaded, err := fileSvc.UploadImage(img, "posts")
		if err == nil {
			req.ImagePath = &uploaded.Path
		}
	}

	post, qualitySignal, err := h.svc.Update(countryID, id, &req, callerID, isAdminUser(caller))
	if err != nil {
		if umErr, ok := err.(userMessageError); ok {
			return utils.BadRequest(c, umErr.UserMessage())
		}
		switch err {
		case services.ErrNotFound:
			return utils.NotFound(c)
		case services.ErrForbidden:
			return utils.Forbidden(c)
		default:
			return utils.InternalError(c, "فشل تحديث المنشور")
		}
	}

	// Handle attachments
	if form, err := c.MultipartForm(); err == nil {
		files := form.File["attachments[]"]
		files = append(files, form.File["attachments"]...)
		if len(files) > 0 {
			fileSvc := h.fileSvc
			if fileSvc == nil {
				fileSvc = services.NewFileService(
					repositories.NewFileRepository(),
				)
			}
			postID := post.ID
			fileCategory := "post_attachment"
			for _, file := range files {
				uploaded, uploadErr := fileSvc.UploadDocument(file, "posts/attachments")
				if uploadErr != nil {
					uploaded, uploadErr = fileSvc.UploadImage(file, "posts/attachments")
				}
				if uploadErr != nil {
					logger.Warn("post attachment upload failed",
						zap.String("filename", file.Filename),
						zap.Error(uploadErr),
					)
					continue
				}
				if _, recErr := fileSvc.CreateRecord(countryID, uploaded, nil, &postID, nil, &fileCategory); recErr != nil {
					logger.Warn("post attachment record creation failed",
						zap.String("path", uploaded.Path),
						zap.Error(recErr),
					)
				}
			}
		}
	}

	if h.notification != nil {
		includeIDs := []uint{}
		if callerID > 0 {
			includeIDs = append(includeIDs, callerID)
		}
		if post.AuthorID != nil {
			includeIDs = append(includeIDs, *post.AuthorID)
		}
		label, theLabel := kindLabels(post.Kind)
		go func() {
			_ = h.notification.NotifyUsersWithPermissions(
				"App\\Notifications\\PostUpdated",
				"تم تحديث "+label,
				fmt.Sprintf("تم تحديث %s: %s", theLabel, post.Title),
				models.PostPath(database.CountryCode(countryID), post.Kind, post.ID),
				[]string{"manage posts", "manage notifications"},
				includeIDs...,
			)
		}()
	}

	return utils.Success(c, "تم تحديث المنشور بنجاح", postWithQuality{Post: post, QualitySignal: qualitySignal})
}

// DashboardToggleStatus toggles post active status
// @Summary Toggle Post Status
// @Description Toggle the is_active status of a post
// @Tags Posts
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param X-Country-Id header string false "Country ID"
// @Param id path int true "Post ID"
// @Success 200 {object} utils.APIResponse{data=models.Post}
// @Failure 400 {object} utils.APIResponse
// @Failure 403 {object} utils.APIResponse
// @Failure 404 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/posts/{id}/toggle-status [post]
func (h *Handler) DashboardToggleStatus(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	countryID, _ := c.Locals("country_id").(database.CountryID)
	caller, _ := c.Locals("user").(*models.User)

	post, err := h.svc.GetByID(countryID, id)
	if err != nil {
		return utils.NotFound(c)
	}

	callerID := uint(0)
	if caller != nil {
		callerID = caller.ID
	}

	newStatus := !post.IsActive
	updatedPost, _, err := h.svc.Update(countryID, id, &services.UpdatePostRequest{
		IsActive: &newStatus,
	}, callerID, isAdminUser(caller))
	if err != nil {
		switch err {
		case services.ErrForbidden:
			return utils.Forbidden(c)
		default:
			return utils.InternalError(c, "فشل تحديث حالة المنشور")
		}
	}

	if h.notification != nil {
		includeIDs := []uint{}
		if callerID > 0 {
			includeIDs = append(includeIDs, callerID)
		}
		if updatedPost.AuthorID != nil {
			includeIDs = append(includeIDs, *updatedPost.AuthorID)
		}
		statusLabel := "تم إلغاء تفعيل"
		if newStatus {
			statusLabel = "تم تفعيل"
		}
		label, theLabel := kindLabels(updatedPost.Kind)
		go func() {
			_ = h.notification.NotifyUsersWithPermissions(
				"App\\Notifications\\PostStatusChanged",
				"تغيير حالة "+label,
				fmt.Sprintf("%s %s: %s", statusLabel, theLabel, updatedPost.Title),
				models.PostPath(database.CountryCode(countryID), updatedPost.Kind, updatedPost.ID),
				[]string{"manage posts", "manage notifications"},
				includeIDs...,
			)
		}()
	}

	return utils.Success(c, "تم تحديث حالة المنشور", updatedPost)
}

// DashboardDelete deletes a post
// @Summary Delete Post
// @Description Delete a post by ID
// @Tags Posts
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param X-Country-Id header string false "Country ID"
// @Param id path int true "Post ID"
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Failure 403 {object} utils.APIResponse
// @Failure 404 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/posts/{id} [delete]
func (h *Handler) DashboardDelete(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	countryID, _ := c.Locals("country_id").(database.CountryID)
	caller, _ := c.Locals("user").(*models.User)

	callerID := uint(0)
	if caller != nil {
		callerID = caller.ID
	}

	post, _ := h.svc.GetByID(countryID, id)

	if err := h.svc.Delete(countryID, id, callerID, isAdminUser(caller)); err != nil {
		switch err {
		case services.ErrNotFound:
			return utils.NotFound(c)
		case services.ErrForbidden:
			return utils.Forbidden(c)
		default:
			return utils.InternalError(c, "فشل حذف المنشور")
		}
	}

	if h.notification != nil && post != nil {
		includeIDs := []uint{}
		if callerID > 0 {
			includeIDs = append(includeIDs, callerID)
		}
		if post.AuthorID != nil {
			includeIDs = append(includeIDs, *post.AuthorID)
		}
		go func(title string) {
			_ = h.notification.NotifyUsersWithPermissions(
				"App\\Notifications\\PostDeleted",
				"تم حذف منشور",
				fmt.Sprintf("تم حذف المنشور: %s", title),
				fmt.Sprintf("/%s/posts", database.CountryCode(countryID)),
				[]string{"manage posts", "manage notifications"},
				includeIDs...,
			)
		}(post.Title)
	}

	return utils.Success(c, "تم حذف المنشور بنجاح", nil)
}

// GetDownloadToken returns a short-lived signed token for a post file download.
func (h *Handler) GetDownloadToken(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	countryID, _ := c.Locals("country_id").(database.CountryID)

	token, err := h.svc.GetSignedDownloadToken(countryID, id)
	if err != nil {
		if err == services.ErrNotFound {
			return utils.NotFound(c)
		}
		return utils.InternalError(c)
	}

	return utils.Success(c, "success", fiber.Map{"token": token})
}

// DownloadFileSigned validates a signed token and serves the post file.
func (h *Handler) DownloadFileSigned(c *fiber.Ctx) error {
	token := strings.TrimSpace(c.Get("X-Download-Token"))
	if token == "" {
		authorization := strings.TrimSpace(c.Get("Authorization"))
		if strings.HasPrefix(authorization, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
		}
	}
	if token == "" {
		token = c.Query("token") // Backward compatibility for previously issued links.
	}
	if token == "" {
		return utils.BadRequest(c, "رمز التحميل مطلوب")
	}

	file, absPath, err := h.svc.GetFileBySignedToken(token)
	if err != nil {
		return utils.Unauthorized(c, "رمز التحميل غير صالح أو منتهي الصلاحية")
	}

	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": file.FileName})
	c.Set("Content-Disposition", disposition)
	c.Set("Content-Type", file.MimeType)
	return c.SendFile(absPath)
}

// kindLabels returns the words notifications use for a post or a news item,
// indefinite then definite.
func kindLabels(kind string) (string, string) {
	if kind == models.PostKindNews {
		return "خبر", "الخبر"
	}
	return "منشور", "المنشور"
}
