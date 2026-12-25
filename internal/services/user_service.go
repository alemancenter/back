package services

import (
	"errors"

	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/repositories"
	"gorm.io/gorm"
)

type UserService interface {
	List(search, status, role, emailVerified string, limit, offset int) ([]models.User, int64, error)
	GetUserActivity(id uint64, limit int) (*repositories.UserActivityData, error)
	// Search matches names. Emails match partially only when matchEmails is set,
	// otherwise only a complete address matches, so members cannot probe for them.
	Search(query string, matchEmails bool) ([]models.User, error)
	ListByRoles(search string, roles []string) ([]models.User, error)
	GetByID(id uint64) (*models.User, error)
	Create(req *CreateUserRequest, callerID uint) (*models.User, error)
	Update(id uint64, req *UpdateUserRequest, callerID uint) (*models.User, error)
	UpdateRolesPermissions(id uint64, req *RolesPermissionsRequest, callerID uint) error
	Delete(id uint64, callerID uint) error
	BulkDelete(ids []uint, callerID uint) (int, error)
	UpdateStatus(ids []uint, status string, callerID uint) error
}

type BulkDeleteUsersResponse struct {
	Deleted int `json:"deleted"`
}

type CreateUserRequest struct {
	Name     string `json:"name" validate:"required,min=2,max=255"`
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required,min=8"`
	Roles    []uint `json:"roles"`
}

type UpdateUserRequest struct {
	Name     string `json:"name" validate:"omitempty,min=2,max=255"`
	Phone    string `json:"phone"`
	JobTitle string `json:"job_title"`
	Gender   string `json:"gender" validate:"omitempty,oneof=male female other"`
	Country  string `json:"country"`
	Status   string `json:"status" validate:"omitempty,oneof=active inactive banned"`
	Password string `json:"password" validate:"omitempty,min=8"`
}

type RolesPermissionsRequest struct {
	Roles       []uint `json:"roles"`
	Permissions []uint `json:"permissions"`
}

type userService struct {
	repo        repositories.UserRepository
	securitySvc SecurityService
}

func NewUserService(repo repositories.UserRepository, securitySvc SecurityService) UserService {
	return &userService{repo: repo, securitySvc: securitySvc}
}

// Test seam only. Production behavior remains InvalidateUserCache.
var invalidateUserServiceCache = InvalidateUserCache

// deniedError carries the message shown in the dashboard and matches ErrForbidden.
type deniedError struct{ message string }

func (e *deniedError) Error() string        { return e.message }
func (e *deniedError) Is(target error) bool { return target == ErrForbidden }

func denied(message string) error { return &deniedError{message: message} }

func privilegeLevel(user *models.User) int {
	switch {
	case user.HasRole("Super Admin"):
		return 2
	case user.IsAdmin():
		return 1
	default:
		return 0
	}
}

// requireAuthorityOver stops callers from changing an account that ranks above
// their own. The route only proves that the caller holds "manage users".
func (s *userService) requireAuthorityOver(user *models.User, callerID uint) error {
	if user == nil || privilegeLevel(user) == 0 {
		return nil
	}
	caller, err := s.findCaller(callerID)
	if err != nil {
		return err
	}
	if privilegeLevel(caller) < privilegeLevel(user) {
		if user.HasRole("Super Admin") {
			return denied("لا يحق لك تعديل حساب Super Admin")
		}
		return denied("لا يحق لك تعديل حساب Admin")
	}
	return nil
}

func (s *userService) findCaller(callerID uint) (*models.User, error) {
	if callerID == 0 {
		return nil, denied("غير مصرح بتنفيذ العملية")
	}
	caller, err := s.repo.FindByID(uint64(callerID))
	if err != nil {
		return nil, MapError(err)
	}
	return caller, nil
}

// authorizeUpdate also covers password resets. Setting someone's password means
// being able to sign in as them, so the caller must already hold every
// permission that account has.
func (s *userService) authorizeUpdate(id uint64, req *UpdateUserRequest, callerID uint) error {
	user, err := s.repo.FindByID(id)
	if err != nil {
		return MapError(err)
	}
	if err := s.requireAuthorityOver(user, callerID); err != nil {
		return err
	}
	if req.Password == "" || uint64(callerID) == id {
		return nil
	}
	caller, err := s.findCaller(callerID)
	if err != nil {
		return err
	}
	if caller.IsAdmin() {
		return nil
	}
	for _, permission := range effectivePermissions(user) {
		if !caller.HasPermission(permission) {
			return denied("لا يحق لك تغيير كلمة مرور حساب يملك صلاحيات لا تملكها")
		}
	}
	return nil
}

func effectivePermissions(user *models.User) []string {
	var names []string
	for _, permission := range user.Permissions {
		names = append(names, permission.Name)
	}
	for _, role := range user.Roles {
		for _, permission := range role.Permissions {
			names = append(names, permission.Name)
		}
	}
	return names
}

// authorizeGrant limits what a caller can hand out: nobody grants a rank above
// their own, and a non-admin cannot grant a permission they do not hold.
// Anything the target already has may stay.
func authorizeGrant(caller, target *models.User, roles []models.Role, permissions []models.Permission) error {
	for _, role := range roles {
		if role.Name == "Super Admin" && !caller.HasRole("Super Admin") {
			return denied("لا يحق لك منح دور Super Admin")
		}
		if role.Name == "Admin" && !caller.IsAdmin() {
			return denied("لا يحق لك منح دور Admin")
		}
	}
	if caller.IsAdmin() {
		return nil
	}
	allowed := func(name string) bool {
		return caller.HasPermission(name) || (target != nil && target.HasPermission(name))
	}
	for _, role := range roles {
		for _, permission := range role.Permissions {
			if !allowed(permission.Name) {
				return denied("لا يحق لك منح دور يحوي صلاحيات لا تملكها")
			}
		}
	}
	for _, permission := range permissions {
		if !allowed(permission.Name) {
			return denied("لا يحق لك منح صلاحية لا تملكها")
		}
	}
	return nil
}

// requireAuthorityOverIDs applies the same protection to bulk
// mutations. Missing/stale IDs retain the previous bulk semantics and are
// ignored here; the repository remains authoritative for the actual mutation.
func (s *userService) requireAuthorityOverIDs(ids []uint, callerID uint) error {
	for _, id := range ids {
		user, err := s.repo.FindByID(uint64(id))
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return MapError(err)
		}

		if err := s.requireAuthorityOver(user, callerID); err != nil {
			return err
		}
	}

	return nil
}

func (s *userService) List(search, status, role, emailVerified string, limit, offset int) ([]models.User, int64, error) {
	return s.repo.List(search, status, role, emailVerified, limit, offset)
}

func (s *userService) GetUserActivity(id uint64, limit int) (*repositories.UserActivityData, error) {
	if _, err := s.repo.FindByID(id); err != nil {
		return nil, MapError(err)
	}
	return s.repo.GetUserActivity(id, limit)
}

func (s *userService) ListByRoles(search string, roles []string) ([]models.User, error) {
	return s.repo.ListByRoles(search, roles)
}

func (s *userService) Search(query string, matchEmails bool) ([]models.User, error) {
	if len(query) < 2 {
		return []models.User{}, nil
	}
	return s.repo.Search(query, matchEmails, 10)
}

func (s *userService) GetByID(id uint64) (*models.User, error) {
	user, err := s.repo.FindByID(id)
	return user, MapError(err)
}

func (s *userService) Create(req *CreateUserRequest, callerID uint) (*models.User, error) {
	count, err := s.repo.CountByEmail(req.Email)
	if err != nil {
		return nil, MapError(err)
	}
	if count > 0 {
		return nil, errors.New("البريد الإلكتروني مستخدم بالفعل")
	}

	user := &models.User{
		Name:   req.Name,
		Email:  req.Email,
		Status: "active",
	}
	if err := user.HashPassword(req.Password); err != nil {
		return nil, MapError(err)
	}

	db := s.repo.GetDB()

	if len(req.Roles) > 0 {
		var requestedRoles []models.Role
		if err := db.Preload("Permissions").Where("id IN ?", req.Roles).Find(&requestedRoles).Error; err != nil {
			return nil, MapError(err)
		}
		if len(requestedRoles) != len(req.Roles) {
			return nil, errors.New("تم إرسال دور غير موجود")
		}

		caller, err := s.findCaller(callerID)
		if err != nil {
			return nil, err
		}
		if err := authorizeGrant(caller, nil, requestedRoles, nil); err != nil {
			return nil, err
		}
	}

	txErr := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(user).Error; err != nil {
			return MapError(err)
		}
		if len(req.Roles) > 0 {
			return AssignRoles(tx, user.ID, req.Roles)
		}
		return nil
	})
	if txErr != nil {
		return nil, errors.New("فشل إنشاء المستخدم")
	}

	if callerID > 0 {
		LogActivity("أنشأ مستخدم: "+user.Email, "User", user.ID, callerID)
	}

	return user, nil
}

func (s *userService) Update(id uint64, req *UpdateUserRequest, callerID uint) (*models.User, error) {
	user, err := s.repo.FindByID(id)
	if err != nil {
		return nil, MapError(err)
	}

	if err := s.authorizeUpdate(id, req, callerID); err != nil {
		return nil, err
	}

	if req.Name != "" {
		user.Name = req.Name
	}
	if req.Phone != "" {
		user.Phone = &req.Phone
	}
	if req.JobTitle != "" {
		user.JobTitle = &req.JobTitle
	}
	if req.Gender != "" {
		user.Gender = &req.Gender
	}
	if req.Country != "" {
		user.Country = &req.Country
	}
	if req.Status != "" {
		user.Status = req.Status
	}
	if req.Password != "" {
		if err := user.HashPassword(req.Password); err != nil {
			return nil, MapError(err)
		}

		// Password changes revoke all previously issued access and refresh tokens.
		user.AuthVersion++
	}

	if err := s.repo.Update(user); err != nil {
		return nil, errors.New("فشل تحديث المستخدم")
	}

	// Auth() caches the complete User object, including status and RBAC state.
	invalidateUserServiceCache(user.ID)

	if callerID > 0 {
		LogActivity("قام بتحديث مستخدم: "+user.Email, "User", user.ID, callerID)
	}

	return user, nil
}

func (s *userService) UpdateRolesPermissions(id uint64, req *RolesPermissionsRequest, callerID uint) error {
	if callerID == 0 {
		return denied("غير مصرح بتنفيذ العملية")
	}

	if uint64(callerID) == id {
		return errors.New("لا يمكنك تعديل أدوارك أو صلاحياتك بنفسك")
	}

	caller, err := s.repo.FindByID(uint64(callerID))
	if err != nil {
		return MapError(err)
	}

	if !caller.HasPermission("manage roles") && !caller.HasRole("Super Admin") {
		return denied("لا تملك صلاحية إدارة الأدوار")
	}

	user, err := s.repo.FindByID(id)
	if err != nil {
		return MapError(err)
	}

	if err := s.requireAuthorityOver(user, callerID); err != nil {
		return err
	}

	db := s.repo.GetDB()

	var requestedRoles []models.Role
	if len(req.Roles) > 0 {
		if err := db.Preload("Permissions").Where("id IN ?", req.Roles).Find(&requestedRoles).Error; err != nil {
			return MapError(err)
		}

		if len(requestedRoles) != len(req.Roles) {
			return errors.New("تم إرسال دور غير موجود")
		}
	}

	var requestedPermissions []models.Permission
	if len(req.Permissions) > 0 {
		if err := db.Where("id IN ?", req.Permissions).Find(&requestedPermissions).Error; err != nil {
			return MapError(err)
		}
		if len(requestedPermissions) != len(req.Permissions) {
			return errors.New("تم إرسال صلاحية غير موجودة")
		}
	}

	if err := authorizeGrant(caller, user, requestedRoles, requestedPermissions); err != nil {
		return err
	}

	if err := AssignRoles(db, user.ID, req.Roles); err != nil {
		return errors.New("فشل تحديث الأدوار")
	}
	if err := AssignPermissions(db, user.ID, req.Permissions); err != nil {
		return errors.New("فشل تحديث الصلاحيات")
	}

	InvalidateUserCache(user.ID)

	return nil
}

func (s *userService) Delete(id uint64, callerID uint) error {
	if callerID > 0 && callerID == uint(id) {
		return errors.New("لا يمكنك حذف حسابك الخاص")
	}

	user, err := s.repo.FindByID(id)
	if err != nil {
		return MapError(err)
	}

	if err := s.requireAuthorityOver(user, callerID); err != nil {
		return err
	}

	if err := s.repo.Delete(user); err != nil {
		return errors.New("فشل حذف المستخدم")
	}

	if callerID > 0 {
		LogActivity("حذف مستخدم: "+user.Email, "User", user.ID, callerID)
	}

	return nil
}

func (s *userService) BulkDelete(ids []uint, callerID uint) (int, error) {
	filteredIDs := make([]uint, 0)
	for _, id := range ids {
		if callerID == 0 || id != callerID {
			filteredIDs = append(filteredIDs, id)
		}
	}

	if len(filteredIDs) == 0 {
		return 0, nil
	}

	if err := s.requireAuthorityOverIDs(filteredIDs, callerID); err != nil {
		return 0, err
	}

	if err := s.repo.BulkDelete(filteredIDs); err != nil {
		return 0, errors.New("فشل حذف المستخدمين المحددين")
	}

	return len(filteredIDs), nil
}

func (s *userService) UpdateStatus(ids []uint, status string, callerID uint) error {
	if err := s.requireAuthorityOverIDs(ids, callerID); err != nil {
		return err
	}

	if err := s.repo.UpdateStatus(ids, status); err != nil {
		return errors.New("فشل تحديث حالة المستخدمين")
	}

	// Auth() checks status from the cached User object.
	InvalidateUserCaches(ids)

	if status == "banned" && s.securitySvc != nil {
		var blockedBy *uint
		if callerID > 0 {
			blockedBy = &callerID
		}
		go s.securitySvc.BlockUserIPs(ids, "user banned", blockedBy)
	}
	return nil
}
