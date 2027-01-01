package services

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/imanjo/fiber-api/internal/config"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/repositories"
	"github.com/imanjo/fiber-api/internal/utils"
	"github.com/imanjo/fiber-api/pkg/logger"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"gorm.io/gorm"
)

// Meta supports each Graph API version for ~2 years from release — v19.0 (Jan 2024) is past
// its sunset date. Bump this alongside SocialLoginButtons.astro's FB.init version when Meta
// ships new releases, rather than leaving both to drift independently.
var facebookEndpoint = oauth2.Endpoint{
	AuthURL:  "https://www.facebook.com/v26.0/dialog/oauth",
	TokenURL: "https://graph.facebook.com/v26.0/oauth/access_token",
}

var (
	ErrEmailAlreadyExists      = errors.New("البريد الإلكتروني مستخدم بالفعل")
	ErrInvalidCredentials      = errors.New("بيانات الاعتماد غير صحيحة")
	ErrAccountInactive         = errors.New("الحساب غير نشط أو محظور")
	ErrRefreshTokenReused      = errors.New("refresh token already consumed")
	ErrInvalidResetToken       = errors.New("رمز إعادة التعيين غير صالح أو منتهي الصلاحية")
	ErrInvalidVerifyToken      = errors.New("رابط التحقق غير صالح أو منتهي الصلاحية")
	ErrAlreadyVerified         = errors.New("البريد الإلكتروني مُحقق بالفعل")
	ErrVerificationEmailFailed = errors.New("تعذر إرسال رسالة تفعيل البريد الإلكتروني")
	ErrRegistrationDisabled    = errors.New("تسجيل الحسابات الجديدة موقوف حاليًا")
)

// IMANJO_LOGIN_TIMING_EQUALIZATION_V2
//
// These hashes are not credentials. They exist only to ensure failed login
// attempts perform equivalent bcrypt work for the two production cost levels.
const dummyLoginPasswordHashCost10 = "$2a$10$FtUiOIYVm/Wuc7kmU8eSAuJ7Ayj/8.ibjL/KCTrzZBFlUh4k/NKS."
const dummyLoginPasswordHashCost12 = "$2a$12$3snD12Q9wqWR24nnzu.37OVoQHp/OUEE..xYfcj/NQlmF1PZbMEqq"

// verifyLoginPassword performs the real password comparison and adds only the
// missing bcrypt work on FAILURE.
//
// Successful logins keep their existing one-hash cost.
//
// Failure work:
//
//	missing user  -> dummy10 + dummy12
//	cost-10 user  -> real10  + dummy12
//	cost-12 user  -> real12  + dummy10
func verifyLoginPassword(passwordHash, password string) bool {
	if strings.TrimSpace(passwordHash) == "" {
		_ = bcrypt.CompareHashAndPassword(
			[]byte(dummyLoginPasswordHashCost10),
			[]byte(password),
		)
		_ = bcrypt.CompareHashAndPassword(
			[]byte(dummyLoginPasswordHashCost12),
			[]byte(password),
		)
		return false
	}

	cost, err := bcrypt.Cost([]byte(passwordHash))
	if err != nil {
		_ = bcrypt.CompareHashAndPassword(
			[]byte(dummyLoginPasswordHashCost10),
			[]byte(password),
		)
		_ = bcrypt.CompareHashAndPassword(
			[]byte(dummyLoginPasswordHashCost12),
			[]byte(password),
		)
		return false
	}

	matched := bcrypt.CompareHashAndPassword(
		[]byte(passwordHash),
		[]byte(password),
	) == nil

	// No timing equalization is needed after successful authentication:
	// the response already proves possession of the correct credential.
	if matched {
		return true
	}

	switch cost {
	case 10:
		_ = bcrypt.CompareHashAndPassword(
			[]byte(dummyLoginPasswordHashCost12),
			[]byte(password),
		)
	case 12:
		_ = bcrypt.CompareHashAndPassword(
			[]byte(dummyLoginPasswordHashCost10),
			[]byte(password),
		)
	default:
		// Unknown future cost: preserve authentication semantics while adding
		// both known production dummy costs on failure rather than creating a
		// new fast-failure path.
		_ = bcrypt.CompareHashAndPassword(
			[]byte(dummyLoginPasswordHashCost10),
			[]byte(password),
		)
		_ = bcrypt.CompareHashAndPassword(
			[]byte(dummyLoginPasswordHashCost12),
			[]byte(password),
		)
	}

	return false
}

func logFailedLoginAttempt(
	email,
	ip,
	userAgent,
	method,
	path string,
) {
	secRepo := repositories.NewSecurityRepository()
	secSvc := NewSecurityService(secRepo)

	secSvc.LogEvent(
		ip,
		models.EventLoginFailed,
		"فشل تسجيل الدخول للبريد: "+email,
		models.SeverityWarning,
		WithRoute(path),
		WithMethod(method),
		WithUserAgent(userAgent),
	)
}

var invalidateCachedUser = InvalidateUserCache
var assignDefaultRole = AssignDefaultRole

var (
	ErrEmailNotDeliverable     = errors.New("email address cannot receive verification messages")
	ErrVerificationRateLimited = errors.New("verification email resend limit exceeded")
)

type GoogleUserInfo struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
	VerifiedEmail bool   `json:"verified_email"`
}

type FacebookUserInfo struct {
	ID      string `json:"id"`
	Email   string `json:"email"`
	Name    string `json:"name"`
	Picture struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	} `json:"picture"`
}

type UpdateProfileInput struct {
	Name        string  `json:"name" form:"name"`
	Phone       *string `json:"phone" form:"phone"`
	JobTitle    *string `json:"job_title" form:"job_title"`
	Gender      *string `json:"gender" form:"gender"`
	Country     *string `json:"country" form:"country"`
	Bio         *string `json:"bio" form:"bio"`
	SocialLinks *string `json:"social_links" form:"social_links"`
	// Set by the upload handler only. The old photo is deleted from disk, so a
	// client-supplied path would let members delete other files.
	ProfilePhotoPath *string `json:"-" form:"-"`
}

// AuthService handles business logic for authentication
type AuthService interface {
	Register(name, email, password string) (*models.User, string, bool, error)
	Login(email, password, ip, userAgent, method, path string) (*models.User, string, error)
	Logout(tokenStr, refreshTokenStr string, user *models.User) error
	RefreshToken(refreshTokenStr string) (accessToken, newRefreshToken string, err error)
	GenerateRefreshTokenForUser(userID uint, email, accessToken string) (string, error)
	UpdateProfile(user *models.User, req *UpdateProfileInput) (*models.User, error)
	ForgotPassword(email string) error
	ResetPassword(token, email, newPassword string) error
	VerifyEmail(id string, hash string) error
	ResendVerification(user *models.User) error
	CheckEmailPreflight(email string) (*EmailPreflightResult, error)
	ChangeUnverifiedEmail(user *models.User, email string) (*models.User, bool, error)
	DeleteAccount(user *models.User, password string, erase func(*models.User) error) error
	GetGoogleOAuthConfig() *oauth2.Config
	LoginOrRegisterGoogleUser(info *GoogleUserInfo, allowRegister bool) (*models.User, string, error)
	GetFacebookOAuthConfig() *oauth2.Config
	LoginOrRegisterFacebookUser(info *FacebookUserInfo, allowRegister bool) (*models.User, string, error)
	UpsertPushToken(userID uint, token, platform string) error
	DeletePushToken(userID uint, token string) error
	CheckEmailAvailable(email string) (bool, error)
}

type UserResponse struct {
	ID               uint                `json:"id"`
	Name             string              `json:"name"`
	Email            string              `json:"email"`
	EmailVerifiedAt  *time.Time          `json:"email_verified_at"`
	Phone            *string             `json:"phone"`
	JobTitle         *string             `json:"job_title"`
	Gender           *string             `json:"gender"`
	Country          *string             `json:"country"`
	Bio              *string             `json:"bio"`
	SocialLinks      map[string]string   `json:"social_links"`
	ProfilePhotoURL  *string             `json:"profile_photo_url"`
	ProfilePhotoPath *string             `json:"profile_photo_path"`
	Status           string              `json:"status"`
	Roles            []models.Role       `json:"roles"`
	Permissions      []models.Permission `json:"permissions"`
	CreatedAt        time.Time           `json:"created_at"`
	LastActivity     *time.Time          `json:"last_activity"`
}

type RegisterResponse struct {
	Success               bool          `json:"success"`
	Message               string        `json:"message"`
	Token                 string        `json:"token"`
	User                  *UserResponse `json:"user"`
	VerificationEmailSent bool          `json:"verification_email_sent"`
}

type EmailPreflightResult struct {
	Email       string `json:"email"`
	Available   bool   `json:"available"`
	Deliverable bool   `json:"deliverable"`
	CanRegister bool   `json:"can_register"`
	Reason      string `json:"reason,omitempty"`
	Suggestion  string `json:"suggestion,omitempty"`
}

type authService struct {
	repo    repositories.UserRepository
	jwtSvc  *JWTService
	mailSvc *MailService
	cfg     *config.Config
}

// NewAuthService creates a new AuthService
func NewAuthService(repo repositories.UserRepository, jwtSvc *JWTService, mailSvc *MailService) AuthService {
	return &authService{
		repo:    repo,
		jwtSvc:  jwtSvc,
		mailSvc: mailSvc,
		cfg:     config.Get(),
	}
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// safeOAuthDisplayName keeps a provider-supplied name only if it looks like a real
// display name; otherwise it falls back to the email's local part, then a generic
// label. Providers normally send clean names, but this stops a junk value from a
// compromised/abused social account landing in the users table.
func safeOAuthDisplayName(raw, email string) string {
	n := utils.NormalizeHumanName(raw)
	if ok, _ := utils.ValidateHumanName(n); ok {
		return n
	}
	if at := strings.IndexByte(email, '@'); at > 1 {
		if local := utils.NormalizeHumanName(email[:at]); local != "" {
			return local
		}
	}
	return "مستخدم"
}

func (s *authService) CheckEmailAvailable(email string) (bool, error) {
	count, err := s.repo.CountByEmail(normalizeEmail(email))
	if err != nil {
		return false, MapError(err)
	}
	return count == 0, nil
}

func (s *authService) CheckEmailPreflight(email string) (*EmailPreflightResult, error) {
	email = normalizeEmail(email)
	result := &EmailPreflightResult{Email: email}

	if email == "" {
		result.Reason = "email_required"
		return result, nil
	}

	available, err := s.CheckEmailAvailable(email)
	if err != nil {
		return nil, err
	}
	result.Available = available
	if !available {
		result.Reason = "already_used"
		result.Suggestion = suggestEmailDomain(email)
		return result, nil
	}

	if isDisposableEmailDomain(email) {
		result.Reason = "disposable_email"
		result.Suggestion = suggestEmailDomain(email)
		return result, nil
	}

	if isTrustedEmailDomain(email) {
		result.Deliverable = true
		result.CanRegister = true
		result.Suggestion = suggestEmailDomain(email)
		return result, nil
	}

	if status, validationErr := validateDeliverableEmail(email); validationErr != nil {
		result.Reason = status
		result.Suggestion = suggestEmailDomain(email)
		return result, nil
	}

	result.Deliverable = true
	result.CanRegister = true
	result.Suggestion = suggestEmailDomain(email)
	return result, nil
}

func (s *authService) Register(name, email, password string) (*models.User, string, bool, error) {
	email = normalizeEmail(email)
	preflight, err := s.CheckEmailPreflight(email)
	if err != nil {
		return nil, "", false, err
	}
	if !preflight.Available {
		return nil, "", false, ErrEmailAlreadyExists
	}
	if !preflight.CanRegister {
		return nil, "", false, ErrEmailNotDeliverable
	}

	count, err := s.repo.CountByEmail(email)
	if err != nil {
		return nil, "", false, MapError(err)
	}
	if count > 0 {
		return nil, "", false, ErrEmailAlreadyExists
	}

	user := models.User{
		Name:   name,
		Email:  email,
		Status: "active",
	}

	if err := user.HashPassword(password); err != nil {
		return nil, "", false, MapError(err)
	}

	if err := s.repo.Create(&user); err != nil {
		return nil, "", false, MapError(err)
	}

	assignDefaultRole(user.ID)

	verificationSent := true
	if err := s.sendVerificationEmail(&user); err != nil {
		verificationSent = false
		logger.Error("failed to send verification email during registration",
			zap.Uint("user_id", user.ID),
			zap.String("email", user.Email),
			zap.Error(err),
		)
	}

	token, err := s.generateAccessTokenForUser(&user)
	if err != nil {
		return nil, "", verificationSent, MapError(err)
	}

	return &user, token, verificationSent, nil
}

func (s *authService) Login(email, password, ip, userAgent, method, path string) (*models.User, string, error) {
	user, err := s.repo.FindByEmail(email)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			// Equalize bcrypt work with failed logins for existing cost-10/cost-12
			// accounts, then follow the same failure logging path.
			_ = verifyLoginPassword("", password)
			logFailedLoginAttempt(
				email,
				ip,
				userAgent,
				method,
				path,
			)
			return nil, "", ErrInvalidCredentials
		}
		return nil, "", MapError(err)
	}

	if !verifyLoginPassword(user.Password, password) {
		logFailedLoginAttempt(
			email,
			ip,
			userAgent,
			method,
			path,
		)
		return nil, "", ErrInvalidCredentials
	}

	if !user.IsActive() {
		return nil, "", ErrAccountInactive
	}

	token, err := s.generateAccessTokenForUser(user)
	if err != nil {
		return nil, "", MapError(err)
	}

	// Update last activity
	now := time.Now()
	user.LastActivity = &now
	_ = s.repo.Update(user)

	return user, token, nil
}

func (s *authService) generateAccessTokenForUser(user *models.User) (string, error) {
	return s.jwtSvc.GenerateTokenWithAuthVersion(
		user.ID,
		user.Email,
		user.AuthVersion,
	)
}

func (s *authService) issueRefreshTokenForVersion(
	userID uint,
	email string,
	authVersion uint64,
) (token string, jti string, err error) {
	token, err = s.jwtSvc.GenerateRefreshTokenWithAuthVersion(
		userID,
		email,
		authVersion,
	)
	if err != nil {
		return "", "", MapError(err)
	}

	claims, err := s.jwtSvc.ValidateRefreshToken(token)
	if err != nil || strings.TrimSpace(claims.ID) == "" {
		return "", "", ErrInvalidCredentials
	}

	return token, claims.ID, nil
}

func (s *authService) generateRefreshTokenForVersion(
	userID uint,
	email string,
	authVersion uint64,
) (string, error) {
	token, jti, err := s.issueRefreshTokenForVersion(
		userID,
		email,
		authVersion,
	)
	if err != nil {
		return "", err
	}

	rdb := database.Redis()
	ctx := context.Background()
	key := rdb.Key("refresh_session", jti)
	ttl := time.Duration(s.cfg.JWT.RefreshHours) * time.Hour

	// Initial/login refresh sessions are registered directly.
	// Rotation uses RotateRefreshSession below so old -> new is atomic.
	if err := rdb.Set(ctx, key, fmt.Sprintf("%d", userID), ttl); err != nil {
		return "", MapError(err)
	}

	return token, nil
}

func (s *authService) GenerateRefreshTokenForUser(userID uint, email, accessToken string) (string, error) {
	claims, err := s.jwtSvc.ValidateToken(accessToken)
	if err != nil || claims.UserID != userID {
		return "", ErrInvalidCredentials
	}

	// Re-read the durable user state before issuing the refresh session.
	// This closes the race where a password reset could occur between access
	// token generation and refresh-token registration.
	user, err := s.repo.FindByID(uint64(userID))
	if err != nil {
		return "", ErrInvalidCredentials
	}

	if claims.AuthVersion != user.AuthVersion {
		return "", ErrInvalidCredentials
	}

	return s.generateRefreshTokenForVersion(
		userID,
		email,
		claims.AuthVersion,
	)
}

func (s *authService) Logout(tokenStr, refreshTokenStr string, user *models.User) error {
	if strings.TrimSpace(tokenStr) != "" {
		claims, err := s.jwtSvc.ValidateToken(tokenStr)
		if err == nil && claims.ExpiresAt != nil {
			hash := sha256.Sum256([]byte(tokenStr))
			record := models.AccessTokenRevocation{TokenHash: fmt.Sprintf("%x", hash), ExpiresAt: claims.ExpiresAt.Time}
			if err := database.DB().Save(&record).Error; err != nil {
				return fmt.Errorf("durable logout revocation failed: %w", err)
			}
		}
	}
	rdb := database.Redis()
	ctx := context.Background()

	var revocationErr error

	// Access-token blacklist is security-sensitive. A Redis write failure must
	// not be reported as a successful server-side logout.
	if strings.TrimSpace(tokenStr) != "" {
		hash := sha256.Sum256([]byte(tokenStr))
		key := rdb.Key("blacklist", fmt.Sprintf("%x", hash))

		if err := rdb.Set(
			ctx,
			key,
			"1",
			time.Duration(s.cfg.JWT.ExpireHours)*time.Hour,
		); err != nil {
			revocationErr = fmt.Errorf(
				"failed to blacklist access token: %w",
				err,
			)
		}
	}

	if strings.TrimSpace(refreshTokenStr) != "" {
		// An invalid/stale refresh cookie does not block local logout. If the
		// token is valid, however, failure to revoke its server-side state is
		// a real logout failure and must be surfaced.
		if claims, err := s.jwtSvc.ValidateRefreshToken(refreshTokenStr); err == nil {
			if strings.TrimSpace(claims.ID) != "" {
				key := rdb.Key("refresh_session", claims.ID)

				if err := rdb.Del(ctx, key); err != nil {
					refreshErr := fmt.Errorf(
						"failed to revoke refresh session: %w",
						err,
					)

					if revocationErr == nil {
						revocationErr = refreshErr
					} else {
						revocationErr = errors.Join(
							revocationErr,
							refreshErr,
						)
					}
				}
			} else {
				// Legacy pre-JTI refresh token: mark it used for the remainder
				// of its lifetime so it cannot migrate after logout.
				hash := sha256.Sum256([]byte(refreshTokenStr))
				legacyKey := rdb.Key(
					"refresh_legacy_used",
					fmt.Sprintf("%x", hash),
				)

				ttl := time.Duration(s.cfg.JWT.RefreshHours) * time.Hour
				if claims.ExpiresAt != nil {
					remaining := time.Until(claims.ExpiresAt.Time)
					if remaining > 0 && remaining < ttl {
						ttl = remaining
					}
				}

				if ttl > 0 {
					if err := rdb.Set(
						ctx,
						legacyKey,
						"1",
						ttl,
					); err != nil {
						refreshErr := fmt.Errorf(
							"failed to revoke legacy refresh token: %w",
							err,
						)

						if revocationErr == nil {
							revocationErr = refreshErr
						} else {
							revocationErr = errors.Join(
								revocationErr,
								refreshErr,
							)
						}
					}
				}
			}
		}
	}

	// Cache eviction is not the security boundary. auth_version is checked
	// against MariaDB and refresh/access revocation is handled above.
	if user != nil {
		_ = rdb.Del(
			ctx,
			rdb.Key("user", fmt.Sprintf("%d", user.ID)),
		)
	}

	return revocationErr
}

func (s *authService) RefreshToken(refreshTokenStr string) (string, string, error) {
	claims, err := s.jwtSvc.ValidateRefreshToken(refreshTokenStr)
	if err != nil {
		return "", "", ErrInvalidCredentials
	}

	user, err := s.repo.FindByID(uint64(claims.UserID))
	if err != nil {
		return "", "", ErrInvalidCredentials
	}
	if !user.IsActive() {
		return "", "", ErrAccountInactive
	}

	authVersion := claims.AuthVersion
	if authVersion != user.AuthVersion {
		return "", "", ErrInvalidCredentials
	}

	// Build the entire successor token pair before consuming the old refresh
	// session. Internal token-generation failures therefore leave the old
	// session usable instead of forcing an unnecessary re-login.
	accessToken, err := s.jwtSvc.GenerateTokenWithAuthVersion(
		user.ID,
		user.Email,
		authVersion,
	)
	if err != nil {
		return "", "", MapError(err)
	}

	newRefresh, newJTI, err := s.issueRefreshTokenForVersion(
		user.ID,
		user.Email,
		authVersion,
	)
	if err != nil {
		return "", "", err
	}

	rdb := database.Redis()
	ctx := context.Background()

	owner := fmt.Sprintf("%d", user.ID)
	newKey := rdb.Key("refresh_session", newJTI)
	newTTL := time.Duration(s.cfg.JWT.RefreshHours) * time.Hour

	if strings.TrimSpace(claims.ID) != "" {
		oldKey := rdb.Key("refresh_session", claims.ID)

		result, err := rdb.RotateRefreshSession(
			ctx,
			oldKey,
			newKey,
			owner,
			newTTL,
		)
		if err != nil {
			return "", "", MapError(err)
		}

		switch result {
		case 1:
			// Atomic old -> new session replacement succeeded.
		case 0:
			return "", "", ErrRefreshTokenReused
		case -1:
			return "", "", ErrInvalidCredentials
		default:
			return "", "", ErrInvalidCredentials
		}
	} else {
		// Compatibility migration for refresh JWTs issued before JTI tracking.
		// The legacy-used marker and first tracked session are committed by one
		// Redis Lua script, so a failure cannot consume the legacy token without
		// creating its successor.
		hash := sha256.Sum256([]byte(refreshTokenStr))
		legacyKey := rdb.Key(
			"refresh_legacy_used",
			fmt.Sprintf("%x", hash),
		)

		legacyTTL := time.Duration(s.cfg.JWT.RefreshHours) * time.Hour
		if claims.ExpiresAt != nil {
			remaining := time.Until(claims.ExpiresAt.Time)
			if remaining > 0 && remaining < legacyTTL {
				legacyTTL = remaining
			}
		}

		if legacyTTL <= 0 {
			return "", "", ErrInvalidCredentials
		}

		migrated, err := rdb.MigrateLegacyRefreshSession(
			ctx,
			legacyKey,
			newKey,
			owner,
			legacyTTL,
			newTTL,
		)
		if err != nil {
			return "", "", MapError(err)
		}
		if !migrated {
			return "", "", ErrRefreshTokenReused
		}
	}

	// Rotation preserves the exact durable authentication version.
	// A concurrent password reset therefore leaves these returned tokens stale
	// instead of upgrading an old session into the new authentication state.
	return accessToken, newRefresh, nil
}

func (s *authService) UpdateProfile(user *models.User, req *UpdateProfileInput) (*models.User, error) {
	updates := make(map[string]interface{})

	if req.Name != "" {
		updates["name"] = req.Name
	}
	if req.Phone != nil {
		updates["phone"] = *req.Phone
	}
	if req.JobTitle != nil {
		updates["job_title"] = *req.JobTitle
	}
	if req.Gender != nil {
		if *req.Gender == "" {
			updates["gender"] = nil
		} else {
			updates["gender"] = *req.Gender
		}
	}
	if req.Country != nil {
		updates["country"] = *req.Country
	}
	if req.Bio != nil {
		updates["bio"] = *req.Bio
	}
	if req.SocialLinks != nil {
		updates["social_links"] = *req.SocialLinks
	}
	if req.ProfilePhotoPath != nil {
		updates["profile_photo_path"] = *req.ProfilePhotoPath
	}

	if len(updates) > 0 {
		if err := s.repo.UpdateFields(user.ID, updates); err != nil {
			return nil, MapError(err)
		}
		invalidateCachedUser(user.ID)
	}

	// Reload user
	updatedUser, err := s.repo.FindByID(uint64(user.ID))
	if err != nil {
		return nil, MapError(err)
	}

	return updatedUser, nil
}

func (s *authService) ForgotPassword(email string) error {
	user, err := s.repo.FindByEmail(email)
	if err != nil {
		// Return nil even if email not found (prevent enumeration)
		return nil
	}

	// Generate reset token
	// Assuming generateSecureToken is available in utils or similar.
	// For now we'll implement a simple one here if not available globally.
	// We'll use the JWTService as a workaround to get a secure random string or generate it directly.
	token := s.jwtSvc.GenerateRandomString(32) // We will need to add this method to JWTService or use a helper
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(token)))

	// Store in Redis with 60-minute expiry. Do not send a reset link unless
	// the server-side reset-token state was persisted successfully.
	rdb := database.Redis()
	ctx := context.Background()
	key := rdb.Key("password_reset", hash)
	if err := rdb.Set(ctx, key, fmt.Sprintf("%d", user.ID), 60*time.Minute); err != nil {
		return MapError(err)
	}

	// Send reset email
	resetURL := fmt.Sprintf("%s/reset-password?token=%s&email=%s",
		s.cfg.Frontend.URL, token, email)
	go func() {
		if err := s.mailSvc.SendPasswordResetEmail(user.Email, user.Name, resetURL); err != nil {
			logger.Error("failed to send password reset email",
				zap.Uint("user_id", user.ID),
				zap.String("email", user.Email),
				zap.Error(err),
			)
		}
	}()

	return nil
}

func (s *authService) ResetPassword(token, email, newPassword string) error {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
	rdb := database.Redis()
	ctx := context.Background()
	key := rdb.Key("password_reset", hash)

	// Consume the reset token atomically. Only one request can successfully
	// use a given reset token, even under concurrent requests.
	userIDStr, consumed, err := rdb.Consume(ctx, key)
	if err != nil {
		return MapError(err)
	}
	if !consumed {
		return ErrInvalidResetToken
	}

	user, err := s.repo.FindByEmail(email)
	// Return the same generic token error whether email is wrong or ID mismatches —
	// different errors here allow an attacker to enumerate valid email addresses.
	if err != nil || fmt.Sprintf("%d", user.ID) != userIDStr {
		return ErrInvalidResetToken
	}

	if err := user.HashPassword(newPassword); err != nil {
		return MapError(err)
	}

	// Increment the durable authentication version in the same User update as
	// the new password. Every JWT issued before this reset immediately carries
	// an older version and becomes invalid.
	user.AuthVersion++

	if err := s.repo.Update(user); err != nil {
		return MapError(err)
	}

	// Evict the cached User object. Security checks below still read the
	// authoritative auth_version directly from MariaDB, so Redis cache loss or
	// stale cache entries cannot resurrect revoked sessions.
	_ = rdb.Del(ctx, rdb.Key("user", fmt.Sprintf("%d", user.ID)))

	return nil
}

func (s *authService) VerifyEmail(id string, token string) error {
	var userID uint64
	fmt.Sscanf(strings.TrimSpace(id), "%d", &userID)
	if userID == 0 || strings.TrimSpace(token) == "" {
		return ErrInvalidVerifyToken
	}

	user, err := s.repo.FindByID(userID)
	if err != nil {
		return MapError(err)
	}
	if user.IsVerified() {
		return ErrAlreadyVerified
	}

	rdb := database.Redis()
	ctx := context.Background()
	tokenHash := hashVerificationToken(token)
	key := emailVerificationKey(rdb, uint(userID), tokenHash)

	storedUserID, err := rdb.Get(ctx, key)
	if err != nil || storedUserID != fmt.Sprintf("%d", userID) {
		return ErrInvalidVerifyToken
	}

	now := time.Now()
	user.EmailVerifiedAt = &now
	if err := s.repo.Update(user); err != nil {
		return MapError(err)
	}
	invalidateCachedUser(user.ID)
	assignDefaultRole(user.ID)

	_ = rdb.Del(ctx, key)
	_, _ = rdb.DeleteByPattern(ctx, rdb.Key("email_verify", fmt.Sprintf("%d", user.ID), "*"))
	return nil
}

func (s *authService) ResendVerification(user *models.User) error {
	if user.IsVerified() {
		return ErrAlreadyVerified
	}
	if !user.CanReceiveEmail() {
		return ErrEmailNotDeliverable
	}
	if err := s.ensureResendAllowed(user.ID); err != nil {
		return err
	}

	if err := s.sendVerificationEmail(user); err != nil {
		logger.Error("failed to resend verification email",
			zap.Uint("user_id", user.ID),
			zap.String("email", user.Email),
			zap.Error(err),
		)
		return ErrVerificationEmailFailed
	}
	return nil
}

func (s *authService) ChangeUnverifiedEmail(user *models.User, email string) (*models.User, bool, error) {
	if user.IsVerified() {
		return nil, false, ErrAlreadyVerified
	}

	email = normalizeEmail(email)
	if email == "" {
		return nil, false, ErrEmailNotDeliverable
	}

	if email != normalizeEmail(user.Email) {
		preflight, err := s.CheckEmailPreflight(email)
		if err != nil {
			return nil, false, err
		}
		if !preflight.Available {
			return nil, false, ErrEmailAlreadyExists
		}
		if !preflight.CanRegister {
			return nil, false, ErrEmailNotDeliverable
		}

		if err := s.repo.UpdateFields(user.ID, map[string]interface{}{
			"email":                email,
			"email_bounce_status":  "active",
			"email_bounce_count":   0,
			"email_last_bounce_at": nil,
			"email_bounce_reason":  nil,
		}); err != nil {
			return nil, false, MapError(err)
		}
		invalidateCachedUser(user.ID)
	}

	updated, err := s.repo.FindByID(uint64(user.ID))
	if err != nil {
		return nil, false, MapError(err)
	}

	verificationSent := true
	if err := s.sendVerificationEmail(updated); err != nil {
		verificationSent = false
		logger.Error("failed to send verification email after email change",
			zap.Uint("user_id", updated.ID),
			zap.String("email", updated.Email),
			zap.Error(err),
		)
	}

	return updated, verificationSent, nil
}

// DeleteAccount checks the password and hands the account to erase, which
// removes it together with everything that belongs to it.
func (s *authService) DeleteAccount(user *models.User, password string, erase func(*models.User) error) error {
	storedUser, err := s.repo.FindByID(uint64(user.ID))
	if err != nil {
		return MapError(err)
	}

	if !storedUser.CheckPassword(password) {
		return ErrInvalidCredentials
	}

	return erase(storedUser)
}

func (s *authService) GetGoogleOAuthConfig() *oauth2.Config {
	cfg := s.cfg.Google
	return &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RedirectURL:  cfg.RedirectURI,
		Scopes:       []string{"openid", "email", "profile"},
		Endpoint:     google.Endpoint,
	}
}

// oauthPhotoIsReplaceable reports whether a stored profile photo came from an
// OAuth provider (so it is safe to refresh on the next login) rather than being
// a file the user uploaded themselves.
func oauthPhotoIsReplaceable(current *string) bool {
	if current == nil || strings.TrimSpace(*current) == "" {
		return true
	}
	p := strings.ToLower(*current)
	return strings.Contains(p, "googleusercontent.com") ||
		strings.Contains(p, "fbsbx.com") ||
		strings.Contains(p, "graph.facebook.com")
}

// facebookAvatarURL returns the stable, non-expiring Graph redirect for a user's
// picture. The picture.data.url from the Graph API is a signed lookaside URL that
// expires within weeks, which is why FB avatars stopped rendering.
func facebookAvatarURL(facebookID string) string {
	facebookID = strings.TrimSpace(facebookID)
	if facebookID == "" {
		return ""
	}
	return "https://graph.facebook.com/" + facebookID + "/picture?type=large"
}

// findOAuthUser looks up the linked account first, so a changed email address
// never moves someone into another person's account.
func (s *authService) findOAuthUser(byProviderID func(string) (*models.User, error), providerID, email string) (*models.User, error) {
	user, err := byProviderID(providerID)
	if err == nil || !errors.Is(err, gorm.ErrRecordNotFound) || email == "" {
		return user, err
	}
	return s.repo.FindByEmail(email)
}

// secureUnverifiedAccountOnOAuthLink handles an account whose email was never
// confirmed. Someone else may have registered it with this address, so once the
// real owner signs in through a provider the old password and sessions end.
func secureUnverifiedAccountOnOAuthLink(user *models.User, replacementPassword string) bool {
	if user.EmailVerifiedAt != nil {
		return false
	}
	if err := user.HashPassword(replacementPassword); err != nil {
		return false
	}
	now := time.Now()
	user.EmailVerifiedAt = &now
	user.AuthVersion++
	return true
}

func (s *authService) LoginOrRegisterGoogleUser(info *GoogleUserInfo, allowRegister bool) (*models.User, string, error) {
	email := normalizeEmail(info.Email)
	if info.ID == "" || email == "" || !info.VerifiedEmail {
		return nil, "", ErrOAuthEmailUnverified
	}
	user, err := s.findOAuthUser(s.repo.FindByGoogleID, info.ID, email)

	if err == gorm.ErrRecordNotFound {
		if !allowRegister {
			return nil, "", ErrRegistrationDisabled
		}
		// Register new user
		now := time.Now()
		user = &models.User{
			Name:            safeOAuthDisplayName(info.Name, info.Email),
			Email:           email,
			GoogleID:        &info.ID,
			EmailVerifiedAt: &now,
			Status:          "active",
		}
		if info.Picture != "" {
			user.ProfilePhotoPath = &info.Picture
		}
		_ = user.HashPassword(s.jwtSvc.GenerateRandomString(32))
		if err := s.repo.Create(user); err != nil {
			return nil, "", MapError(err)
		}
		assignDefaultRole(user.ID)
	} else if err != nil {
		return nil, "", MapError(err)
	} else {
		// The provider vouches only for the address it sent.
		secured := normalizeEmail(user.Email) == email && secureUnverifiedAccountOnOAuthLink(user, s.jwtSvc.GenerateRandomString(32))
		needsUpdate := secured
		if user.GoogleID == nil || *user.GoogleID != info.ID {
			user.GoogleID = &info.ID
			needsUpdate = true
		}
		// Refresh the Google photo unless the user uploaded their own — Google
		// rotates these URLs, so a stored one can go stale.
		if info.Picture != "" && oauthPhotoIsReplaceable(user.ProfilePhotoPath) &&
			(user.ProfilePhotoPath == nil || *user.ProfilePhotoPath != info.Picture) {
			user.ProfilePhotoPath = &info.Picture
			needsUpdate = true
		}
		if needsUpdate {
			if err := s.repo.Update(user); err != nil && secured {
				return nil, "", MapError(err)
			}
			invalidateCachedUser(user.ID)
		}
	}

	token, err := s.generateAccessTokenForUser(user)
	if err != nil {
		return nil, "", MapError(err)
	}

	return user, token, nil
}

func (s *authService) GetFacebookOAuthConfig() *oauth2.Config {
	cfg := s.cfg.Facebook
	return &oauth2.Config{
		ClientID:     cfg.AppID,
		ClientSecret: cfg.AppSecret,
		RedirectURL:  cfg.RedirectURI,
		Scopes:       []string{"public_profile", "email"},
		Endpoint:     facebookEndpoint,
	}
}

func (s *authService) LoginOrRegisterFacebookUser(info *FacebookUserInfo, allowRegister bool) (*models.User, string, error) {
	email := normalizeEmail(info.Email)
	if info.ID == "" {
		return nil, "", ErrOAuthEmailUnverified
	}
	user, err := s.findOAuthUser(s.repo.FindByFacebookID, info.ID, email)

	if err == gorm.ErrRecordNotFound {
		if !allowRegister {
			return nil, "", ErrRegistrationDisabled
		}
		// Accounts created by phone number have no email, and people may also
		// decline to share it. An account here cannot exist without one.
		if email == "" {
			return nil, "", ErrOAuthEmailUnverified
		}
		now := time.Now()
		user = &models.User{
			Name:            safeOAuthDisplayName(info.Name, info.Email),
			Email:           email,
			FacebookID:      &info.ID,
			EmailVerifiedAt: &now,
			Status:          "active",
		}
		if avatar := facebookAvatarURL(info.ID); avatar != "" {
			user.ProfilePhotoPath = &avatar
		}
		_ = user.HashPassword(s.jwtSvc.GenerateRandomString(32))
		if err := s.repo.Create(user); err != nil {
			return nil, "", MapError(err)
		}
		assignDefaultRole(user.ID)
	} else if err != nil {
		return nil, "", MapError(err)
	} else {
		// The provider vouches only for the address it sent.
		secured := normalizeEmail(user.Email) == email && secureUnverifiedAccountOnOAuthLink(user, s.jwtSvc.GenerateRandomString(32))
		needsUpdate := secured
		if user.FacebookID == nil || *user.FacebookID != info.ID {
			user.FacebookID = &info.ID
			needsUpdate = true
		}
		if avatar := facebookAvatarURL(info.ID); avatar != "" && oauthPhotoIsReplaceable(user.ProfilePhotoPath) &&
			(user.ProfilePhotoPath == nil || *user.ProfilePhotoPath != avatar) {
			user.ProfilePhotoPath = &avatar
			needsUpdate = true
		}
		if needsUpdate {
			if err := s.repo.Update(user); err != nil && secured {
				return nil, "", MapError(err)
			}
			invalidateCachedUser(user.ID)
		}
	}

	token, err := s.generateAccessTokenForUser(user)
	if err != nil {
		return nil, "", MapError(err)
	}

	return user, token, nil
}

func (s *authService) UpsertPushToken(userID uint, token, platform string) error {
	pushToken := &models.PushToken{
		UserID:   userID,
		Token:    token,
		Platform: platform,
	}
	return s.repo.UpsertPushToken(pushToken)
}

func (s *authService) DeletePushToken(userID uint, token string) error {
	return s.repo.DeletePushToken(userID, token)
}

// --- Helper functions ---

const emailVerificationTTL = 24 * time.Hour

var typoDomainSuggestions = map[string]string{
	"gamil.com":   "gmail.com",
	"gmial.com":   "gmail.com",
	"gmail.co":    "gmail.com",
	"gmail.con":   "gmail.com",
	"hotmial.com": "hotmail.com",
	"hotmai.com":  "hotmail.com",
	"outlok.com":  "outlook.com",
	"outlook.co":  "outlook.com",
	"yaho.com":    "yahoo.com",
	"yahoo.co":    "yahoo.com",
	"icloud.co":   "icloud.com",
}

var disposableEmailDomains = map[string]bool{
	"10minutemail.com":  true,
	"guerrillamail.com": true,
	"mailinator.com":    true,
	"tempmail.com":      true,
	"temp-mail.org":     true,
	"yopmail.com":       true,
	"throwawaymail.com": true,
	"trashmail.com":     true,
}

var trustedEmailDomains = map[string]bool{
	"gmail.com":      true,
	"googlemail.com": true,
	"hotmail.com":    true,
	"outlook.com":    true,
	"live.com":       true,
	"msn.com":        true,
	"yahoo.com":      true,
	"icloud.com":     true,
	"me.com":         true,
	"proton.me":      true,
	"protonmail.com": true,
}

func hashVerificationToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return fmt.Sprintf("%x", sum)
}

func emailVerificationKey(rdb *database.RedisManager, userID uint, tokenHash string) string {
	return rdb.Key("email_verify", fmt.Sprintf("%d", userID), tokenHash)
}

func emailDomain(email string) string {
	parts := strings.Split(normalizeEmail(email), "@")
	if len(parts) != 2 {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

func isDisposableEmailDomain(email string) bool {
	return disposableEmailDomains[emailDomain(email)]
}

func isTrustedEmailDomain(email string) bool {
	return trustedEmailDomains[emailDomain(email)]
}

func suggestEmailDomain(email string) string {
	email = normalizeEmail(email)
	parts := strings.Split(email, "@")
	if len(parts) != 2 || parts[0] == "" {
		return ""
	}
	if suggestion := typoDomainSuggestions[parts[1]]; suggestion != "" {
		return parts[0] + "@" + suggestion
	}
	return ""
}

func (s *authService) ensureResendAllowed(userID uint) error {
	rdb := database.Redis()
	ctx := context.Background()
	minuteKey := rdb.Key("email_verify_resend_minute", fmt.Sprintf("%d", userID))
	if exists, _ := rdb.Exists(ctx, minuteKey); exists {
		return ErrVerificationRateLimited
	}

	hourKey := rdb.Key("email_verify_resend_hour", fmt.Sprintf("%d", userID))
	current, _ := rdb.Get(ctx, hourKey)
	count := 0
	if current != "" {
		_, _ = fmt.Sscanf(current, "%d", &count)
	}
	if count >= 5 {
		return ErrVerificationRateLimited
	}

	_ = rdb.Set(ctx, minuteKey, "1", time.Minute)
	_ = rdb.Set(ctx, hourKey, fmt.Sprintf("%d", count+1), time.Hour)
	return nil
}

func (s *authService) verificationFrontendURL(user *models.User, token string) string {
	frontendURL := strings.TrimRight(strings.TrimSpace(s.cfg.Frontend.URL), "/")
	if frontendURL == "" {
		frontendURL = strings.TrimRight(strings.TrimSpace(s.cfg.App.URL), "/")
	}
	return fmt.Sprintf("%s/verify-email/%d/%s", frontendURL, user.ID, token)
}

func (s *authService) sendVerificationEmail(user *models.User) error {
	rdb := database.Redis()
	ctx := context.Background()

	// Invalidate older verification links for this user before issuing a new one.
	_, _ = rdb.DeleteByPattern(ctx, rdb.Key("email_verify", fmt.Sprintf("%d", user.ID), "*"))

	token := s.jwtSvc.GenerateRandomString(48)
	tokenHash := hashVerificationToken(token)
	key := emailVerificationKey(rdb, user.ID, tokenHash)
	if err := rdb.Set(ctx, key, fmt.Sprintf("%d", user.ID), emailVerificationTTL); err != nil {
		return MapError(err)
	}

	verifyURL := s.verificationFrontendURL(user, token)
	if err := s.mailSvc.SendVerificationEmail(user.Email, user.Name, verifyURL); err != nil {
		_ = rdb.Del(ctx, key)
		return MapError(err)
	}
	return nil
}
