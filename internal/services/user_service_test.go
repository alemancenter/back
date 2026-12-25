package services

import (
	"errors"
	"testing"

	"github.com/imanjo/fiber-api/internal/models"
	"gorm.io/gorm"
)

func perm(names ...string) (out []models.Permission) {
	for _, n := range names {
		out = append(out, models.Permission{Name: n})
	}
	return
}

func rbacUsers() map[uint64]*models.User {
	return map[uint64]*models.User{
		1: {ID: 1, Roles: []models.Role{{Name: "Super Admin"}}},
		2: {ID: 2, Roles: []models.Role{{Name: "Admin"}}},
		3: {ID: 3, Roles: []models.Role{{Name: "UserManager", Permissions: perm("manage users", "manage roles")}}},
		4: {ID: 4, Roles: []models.Role{{Name: "User"}}},
		5: {ID: 5, Roles: []models.Role{{Name: "Settings", Permissions: perm("manage settings")}}},
		6: {ID: 6, Roles: []models.Role{{Name: "Admin"}}},
	}
}

func newRBACUserService(t *testing.T) (UserService, *int) {
	t.Helper()
	users := rbacUsers()
	updates := 0
	repo := &MockUserRepository{
		FindByIDFunc: func(id uint64) (*models.User, error) {
			if u, ok := users[id]; ok {
				return u, nil
			}
			return nil, gorm.ErrRecordNotFound
		},
		UpdateFunc: func(*models.User) error { updates++; return nil },
	}
	original := invalidateUserServiceCache
	invalidateUserServiceCache = func(uint) {}
	t.Cleanup(func() { invalidateUserServiceCache = original })
	return NewUserService(repo, nil), &updates
}

func TestUserUpdateRespectsPrivilegeLevels(t *testing.T) {
	cases := []struct {
		name   string
		target uint64
		req    UpdateUserRequest
		denied bool
		caller uint
	}{
		{"manager resets admin password", 2, UpdateUserRequest{Password: "NewPassw0rd"}, true, 3},
		{"manager renames admin", 2, UpdateUserRequest{Name: "Someone"}, true, 3},
		{"manager touches super admin", 1, UpdateUserRequest{Name: "Someone"}, true, 3},
		{"admin touches super admin", 1, UpdateUserRequest{Name: "Someone"}, true, 2},
		{"manager resets password of holder of a permission they lack", 5, UpdateUserRequest{Password: "NewPassw0rd"}, true, 3},
		{"manager renames that holder", 5, UpdateUserRequest{Name: "Someone"}, false, 3},
		{"manager resets member password", 4, UpdateUserRequest{Password: "NewPassw0rd"}, false, 3},
		{"admin edits another admin", 6, UpdateUserRequest{Name: "Someone"}, false, 2},
		{"admin resets staff password", 5, UpdateUserRequest{Password: "NewPassw0rd"}, false, 2},
		{"super admin edits admin", 2, UpdateUserRequest{Password: "NewPassw0rd"}, false, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, updates := newRBACUserService(t)
			req := tc.req
			// callerID is only read for authorization here; activity logging needs a database.
			err := svc.(*userService).authorizeUpdate(tc.target, &req, tc.caller)
			if tc.denied != errors.Is(err, ErrForbidden) {
				t.Fatalf("denied=%v, err=%v", tc.denied, err)
			}
			if tc.denied {
				if _, err := svc.Update(tc.target, &req, tc.caller); !errors.Is(err, ErrForbidden) || *updates != 0 {
					t.Fatalf("Update must refuse before writing: err=%v writes=%d", err, *updates)
				}
			}
		})
	}
}

func TestManagerCannotDeleteOrSuspendAdmin(t *testing.T) {
	svc, _ := newRBACUserService(t)
	if err := svc.Delete(2, 3); !errors.Is(err, ErrForbidden) {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := svc.BulkDelete([]uint{4, 2}, 3); !errors.Is(err, ErrForbidden) {
		t.Fatalf("BulkDelete: %v", err)
	}
	if err := svc.UpdateStatus([]uint{2}, "banned", 3); !errors.Is(err, ErrForbidden) {
		t.Fatalf("UpdateStatus: %v", err)
	}
}

func TestGrantingRolesCannotExceedCallersOwnPower(t *testing.T) {
	u := rbacUsers()
	admin := models.Role{Name: "Admin"}
	super := models.Role{Name: "Super Admin"}
	settings := models.Role{Name: "Settings", Permissions: perm("manage settings")}
	users := models.Role{Name: "Users", Permissions: perm("manage users")}
	cases := []struct {
		name   string
		caller *models.User
		target *models.User
		roles  []models.Role
		perms  []models.Permission
		denied bool
	}{
		{"manager grants Admin", u[3], u[4], []models.Role{admin}, nil, true},
		{"admin grants Super Admin", u[2], u[4], []models.Role{super}, nil, true},
		{"manager grants role with a permission they lack", u[3], u[4], []models.Role{settings}, nil, true},
		{"manager grants direct permission they lack", u[3], u[4], nil, perm("manage settings"), true},
		{"manager keeps what the target already has", u[3], u[5], []models.Role{settings}, nil, false},
		{"manager grants what they hold", u[3], u[4], []models.Role{users}, nil, false},
		{"admin grants Admin", u[2], u[4], []models.Role{admin}, nil, false},
		{"super grants Super Admin", u[1], u[4], []models.Role{super}, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := authorizeGrant(tc.caller, tc.target, tc.roles, tc.perms); tc.denied != errors.Is(err, ErrForbidden) {
				t.Fatalf("denied=%v, err=%v", tc.denied, err)
			}
		})
	}
}
