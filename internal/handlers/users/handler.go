package users

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
	"github.com/gofiber/fiber/v2"
)

// Handler contains user management route handlers
type Handler struct {
	svc          services.UserService
	notification services.NotificationService
}

// New creates a new users Handler
func New(svc services.UserService, notification services.NotificationService) *Handler {
	return &Handler{svc: svc, notification: notification}
}

// serviceError answers 403 when the caller lacks the authority for a change.
func serviceError(c *fiber.Ctx, err error) error {
	if errors.Is(err, services.ErrForbidden) {
		return utils.Forbidden(c, err.Error())
	}
	return utils.InternalError(c, err.Error())
}

// teamMember is what the public may see about staff. Adding a field here
// publishes it, so never put contact or account data in it.
type teamMember struct {
	ID              uint     `json:"id"`
	Name            string   `json:"name"`
	JobTitle        *string  `json:"job_title,omitempty"`
	Bio             *string  `json:"bio,omitempty"`
	ProfilePhotoURL string   `json:"profile_photo_url,omitempty"`
	Roles           []string `json:"roles"`
}

var teamRoles = map[string]bool{
	"admin": true, "administrator": true, "super admin": true, "superadmin": true,
	"supervisor": true, "moderator": true,
	"مشرف": true, "مدير": true, "ادمن": true, "إدمن": true,
}

func teamMembers(users []models.User, storageURL, role string) []teamMember {
	team := []teamMember{}
	for _, u := range users {
		var roles []string
		matches := false
		for _, r := range u.Roles {
			if teamRoles[strings.ToLower(strings.TrimSpace(r.Name))] {
				roles = append(roles, r.Name)
				matches = matches || role == "" || strings.EqualFold(r.Name, role)
			}
		}
		if !matches {
			continue
		}
		photo := ""
		if u.ProfilePhotoPath != nil && *u.ProfilePhotoPath != "" {
			photo = *u.ProfilePhotoPath
			if !strings.HasPrefix(photo, "https://") && !strings.HasPrefix(photo, "http://") {
				photo = storageURL + "/" + photo
			}
		}
		team = append(team, teamMember{ID: u.ID, Name: u.Name, JobTitle: u.JobTitle, Bio: u.Bio, ProfilePhotoURL: photo, Roles: roles})
	}
	return team
}

// memberResult is one row of the recipient picker.
type memberResult struct {
	ID               uint    `json:"id"`
	Name             string  `json:"name"`
	Email            string  `json:"email,omitempty"`
	ProfilePhotoPath *string `json:"profile_photo_path,omitempty"`
}

func canSeeEmails(caller *models.User) bool {
	return caller != nil && (caller.IsAdmin() || caller.HasPermission("manage users"))
}

func searchResults(users []models.User, caller *models.User) []memberResult {
	results := make([]memberResult, 0, len(users))
	for _, u := range users {
		row := memberResult{ID: u.ID, Name: u.Name, ProfilePhotoPath: u.ProfilePhotoPath}
		if canSeeEmails(caller) {
			row.Email = u.Email
		}
		results = append(results, row)
	}
	return results
}

// Team returns the public team page — only users with admin/supervisor/moderator roles.
// No authentication required.
// @Summary Public Team List
// @Tags Users
// @Produce json
// @Param search query string false "Search by name"
// @Param role   query string false "Filter by role name"
// @Success 200 {object} utils.APIResponse{data=[]models.User}
// @Router /team [get]
func (h *Handler) Team(c *fiber.Ctx) error {
	search := c.Query("search")
	role := c.Query("role")

	users, err := h.svc.ListByRoles(search, teamRoleNames())
	if err != nil {
		return utils.InternalError(c)
	}
	return utils.Success(c, "success", teamMembers(users, config.Get().Storage.URL, role))
}

func teamRoleNames() []string {
	names := make([]string, 0, len(teamRoles))
	for name := range teamRoles {
		names = append(names, name)
	}
	return names
}

// List returns a paginated list of users
// @Summary List Users
// @Description Returns a paginated list of all users
// @Tags Users
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param search query string false "Search query"
// @Param status query string false "Filter by status"
// @Param role query string false "Filter by role"
// @Param email_verified query string false "Filter by email verification (verified/unverified)"
// @Param page query int false "Page number"
// @Param limit query int false "Items per page"
// @Success 200 {object} utils.APIResponse{data=[]services.UserResponse}
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/users [get]
func (h *Handler) List(c *fiber.Ctx) error {
	pag := utils.GetPagination(c)
	search := c.Query("search")
	status := c.Query("status")
	role := c.Query("role")
	emailVerified := c.Query("email_verified")

	users, total, err := h.svc.List(search, status, role, emailVerified, pag.PerPage, pag.Offset)
	if err != nil {
		return utils.InternalError(c)
	}

	return utils.Paginated(c, "success", users, pag.BuildMeta(total))
}

// Activity returns the user's recent sessions, locations, IP addresses and audit events.
// @Router /dashboard/users/{user}/activity [get]
func (h *Handler) Activity(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("user"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}
	limit := c.QueryInt("limit", 30)
	data, err := h.svc.GetUserActivity(id, limit)
	if err != nil {
		if err == services.ErrNotFound {
			return utils.NotFound(c)
		}
		return utils.InternalError(c, "تعذّر جلب نشاط المستخدم")
	}
	return utils.Success(c, "success", data)
}

// Search searches users by name or email (autocomplete for messaging).
// Accepts ?search= or ?q= for compatibility.
// @Summary Search Users
// @Description Search users by name or email (used for autocomplete)
// @Tags Users
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param q query string false "Search query"
// @Success 200 {object} utils.APIResponse{data=[]services.UserResponse}
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/users/search [get]
func (h *Handler) Search(c *fiber.Ctx) error {
	q := c.Query("search", c.Query("q", ""))
	caller, _ := c.Locals("user").(*models.User)
	users, err := h.svc.Search(q, canSeeEmails(caller))
	if err != nil {
		return utils.InternalError(c)
	}
	return utils.Success(c, "success", searchResults(users, caller))
}

// Show returns a single user
// @Summary Get User
// @Description Get user details by ID
// @Tags Users
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param user path int true "User ID"
// @Success 200 {object} utils.APIResponse{data=services.UserResponse}
// @Failure 400 {object} utils.APIResponse
// @Failure 404 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/users/{user} [get]
func (h *Handler) Show(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("user"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	user, err := h.svc.GetByID(id)
	if err != nil {
		if err == services.ErrNotFound {
			return utils.NotFound(c)
		}
		return utils.InternalError(c)
	}

	return utils.Success(c, "success", user)
}

// Create creates a new user
// @Summary Create User
// @Description Create a new user from the dashboard
// @Tags Users
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param request body services.CreateUserRequest true "User data"
// @Success 201 {object} utils.APIResponse{data=services.UserResponse}
// @Failure 400 {object} utils.APIResponse
// @Failure 422 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/users [post]
func (h *Handler) Create(c *fiber.Ctx) error {
	var req services.CreateUserRequest
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}

	if errs := utils.Validate(req); errs != nil {
		return utils.ValidationError(c, errs)
	}

	var callerID uint
	if callerUser, ok := c.Locals("user").(*models.User); ok {
		callerID = uint(callerUser.ID)
	}

	user, err := h.svc.Create(&req, callerID)
	if err != nil {
		if err.Error() == "البريد الإلكتروني مستخدم بالفعل" {
			return utils.ValidationError(c, map[string]string{"email": err.Error()})
		}
		return serviceError(c, err)
	}

	return utils.Created(c, "تم إنشاء المستخدم بنجاح", user)
}

// Update updates a user
// @Summary Update User
// @Description Update an existing user from the dashboard
// @Tags Users
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param user path int true "User ID"
// @Param request body services.UpdateUserRequest true "User data"
// @Success 200 {object} utils.APIResponse{data=services.UserResponse}
// @Failure 400 {object} utils.APIResponse
// @Failure 422 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/users/{user} [put]
func (h *Handler) Update(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("user"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	var req services.UpdateUserRequest
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}

	if errs := utils.Validate(req); errs != nil {
		return utils.ValidationError(c, errs)
	}

	var callerID uint
	if callerUser, ok := c.Locals("user").(*models.User); ok {
		callerID = uint(callerUser.ID)
	}

	user, err := h.svc.Update(id, &req, callerID)
	if err != nil {
		return serviceError(c, err)
	}

	return utils.Success(c, "تم تحديث المستخدم بنجاح", user)
}

// UpdateRolesPermissions updates user roles and permissions
// @Summary Update User Roles
// @Description Update the roles and direct permissions for a specific user
// @Tags Users
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param user path int true "User ID"
// @Param request body services.RolesPermissionsRequest true "Roles and permissions data"
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Failure 404 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/users/{user}/roles-permissions [put]
func (h *Handler) UpdateRolesPermissions(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("user"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	caller, ok := c.Locals("user").(*models.User)
	if !ok || caller == nil {
		return utils.Unauthorized(c)
	}

	if caller.ID == uint(id) {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"success": false,
			"message": "لا يمكنك تعديل أدوارك أو صلاحياتك بنفسك",
		})
	}

	var req services.RolesPermissionsRequest
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}

	if err := h.svc.UpdateRolesPermissions(id, &req, caller.ID); err != nil {
		if err == services.ErrNotFound {
			return utils.NotFound(c)
		}
		return serviceError(c, err)
	}

	if h.notification != nil {
		go func() {
			data, _ := json.Marshal(map[string]string{
				"title":      "تم تحديث صلاحياتك",
				"message":    "تم تحديث أدوارك وصلاحياتك في النظام",
				"action_url": "/dashboard",
			})
			_, _ = h.notification.Create("App\\Notifications\\RolesUpdated", uint(id), string(data))
		}()
	}

	return utils.Success(c, "تم تحديث الأدوار والصلاحيات بنجاح", nil)
}

// Delete deletes a user
// @Summary Delete User
// @Description Delete a user by ID
// @Tags Users
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param user path int true "User ID"
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Failure 404 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/users/{user} [delete]
func (h *Handler) Delete(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("user"), 10, 64)
	if err != nil {
		return utils.BadRequest(c, "معرف غير صحيح")
	}

	var callerID uint
	if callerUser, ok := c.Locals("user").(*models.User); ok {
		callerID = uint(callerUser.ID)
	}

	if err := h.svc.Delete(id, callerID); err != nil {
		if err.Error() == "لا يمكنك حذف حسابك الخاص" {
			return utils.BadRequest(c, err.Error())
		}
		if err == services.ErrNotFound {
			return utils.NotFound(c)
		}
		return serviceError(c, err)
	}

	return utils.Success(c, "تم حذف المستخدم بنجاح", nil)
}

type BulkDeleteRequest struct {
	IDs []uint `json:"ids" validate:"required,min=1"`
}

// BulkDelete deletes multiple users
// @Summary Bulk Delete Users
// @Description Delete multiple users by providing a list of IDs
// @Tags Users
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param request body BulkDeleteRequest true "List of user IDs to delete"
// @Success 200 {object} utils.APIResponse{data=services.BulkDeleteUsersResponse}
// @Failure 400 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/users/bulk-delete [post]
func (h *Handler) BulkDelete(c *fiber.Ctx) error {
	var req BulkDeleteRequest
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}

	var callerID uint
	if callerUser, ok := c.Locals("user").(*models.User); ok {
		callerID = uint(callerUser.ID)
	}

	deletedCount, err := h.svc.BulkDelete(req.IDs, callerID)
	if err != nil {
		return serviceError(c, err)
	}

	return utils.Success(c, "تم حذف المستخدمين المحددين", services.BulkDeleteUsersResponse{Deleted: deletedCount})
}

type UpdateStatusRequest struct {
	IDs    []uint `json:"ids" validate:"required,min=1"`
	Status string `json:"status" validate:"required,oneof=active inactive banned"`
}

// UpdateStatus updates status for multiple users
// @Summary Bulk Update Users Status
// @Description Update the status (active, inactive, banned) for multiple users simultaneously
// @Tags Users
// @Accept json
// @Produce json
// @Security BearerAuth
// @Security FrontendKeyAuth
// @Param request body UpdateStatusRequest true "List of IDs and new status"
// @Success 200 {object} utils.APIResponse
// @Failure 400 {object} utils.APIResponse
// @Failure 422 {object} utils.APIResponse
// @Failure 500 {object} utils.APIResponse
// @Router /dashboard/users/update-status [post]
func (h *Handler) UpdateStatus(c *fiber.Ctx) error {
	var req UpdateStatusRequest
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}

	if errs := utils.Validate(req); errs != nil {
		return utils.ValidationError(c, errs)
	}

	var callerID uint
	if callerUser, ok := c.Locals("user").(*models.User); ok {
		callerID = uint(callerUser.ID)
	}

	if err := h.svc.UpdateStatus(req.IDs, req.Status, callerID); err != nil {
		return serviceError(c, err)
	}

	return utils.Success(c, "تم تحديث حالة المستخدمين بنجاح", nil)
}
