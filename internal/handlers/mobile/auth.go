package mobile

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/services"
	"github.com/imanjo/fiber-api/internal/utils"
	"github.com/imanjo/fiber-api/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

const (
	sessionLife = 60 * 24 * time.Hour
	// rotationGrace lets the app repeat a refresh whose reply never arrived.
	rotationGrace = time.Minute
)

var (
	errSession = errors.New("invalid session")
	// Plain ASCII only: the database treats é as e and skips invisible characters,
	// so other spellings of one address would each get their own attempt limit.
	emailPattern = regexp.MustCompile(`^[!-?A-~]+@[!-?A-~]+\.[!-?A-~]+$`)
)

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Hash is how the app's one-time values are stored.
func Hash(s string) string { return hash(s) }

func secret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (h *Handler) hasPassword(u *models.User) bool {
	// An account made through Google or Facebook gets a random password that
	// nobody knows, so the app must not ask for it.
	return u.GoogleID == nil && u.FacebookID == nil
}

func (h *Handler) meItem(u *models.User) Me {
	return Me{ID: u.ID, Name: u.Name, Email: u.Email, Verified: u.IsVerified(), Photo: photo(u), HasPassword: h.hasPassword(u)}
}

func (h *Handler) access(u *models.User) (string, error) {
	return h.jwt.GenerateTokenWithAuthVersion(u.ID, u.Email, u.AuthVersion)
}

// signIn opens a session for this installation and answers with its tokens.
func (h *Handler) signIn(c *fiber.Ctx, u *models.User, message string) error {
	refresh, err := secret()
	if err != nil {
		return utils.InternalError(c)
	}
	installation, _ := c.Locals("installation").(string)
	platform := c.Get("X-App-Platform")
	if platform != "android" && platform != "ios" {
		platform = "other"
	}
	now := time.Now().UTC()
	db := database.DB()
	// One session per installation: a new sign-in replaces the old one.
	if err := db.Where("installation_id = ? OR expires_at < ?", installation, now).Delete(&models.MobileSession{}).Error; err != nil {
		return fail(c, err)
	}
	row := models.MobileSession{UserID: u.ID, TokenHash: hash(refresh), RotatedAt: now, AuthVersion: u.AuthVersion,
		InstallationID: installation, Platform: platform, ExpiresAt: now.Add(sessionLife)}
	if err := db.Create(&row).Error; err != nil {
		return fail(c, err)
	}
	token, err := h.access(u)
	if err != nil {
		return utils.InternalError(c)
	}
	return utils.Success(c, message, fiber.Map{"token": token, "refresh_token": refresh, "user": h.meItem(u)})
}

func (h *Handler) Register(c *fiber.Ctx) error {
	var req struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}
	req.Name, req.Email = clean(req.Name), strings.TrimSpace(req.Email)
	switch {
	case len([]rune(req.Name)) < 2 || len([]rune(req.Name)) > 80:
		return utils.BadRequest(c, "اكتب اسمًا من حرفين إلى 80 حرفًا")
	case !emailPattern.MatchString(req.Email) || len(req.Email) > 190:
		return utils.BadRequest(c, "اكتب بريدًا إلكترونيًا صحيحًا")
	case len(req.Password) < 8 || len(req.Password) > 72:
		return utils.BadRequest(c, "كلمة المرور من 8 إلى 72 حرفًا")
	}
	if signInLimit(c, "register", req.Email, 3, time.Hour) {
		return tooMany(c, time.Hour)
	}
	if !h.registrationOpen(c) {
		return utils.ForbiddenCode(c, "REGISTRATION_DISABLED", "تسجيل الحسابات الجديدة موقوف حاليًا")
	}
	user, _, sent, err := h.auth.Register(req.Name, req.Email, req.Password)
	switch {
	case errors.Is(err, services.ErrEmailAlreadyExists):
		return utils.BadRequest(c, "هذا البريد مسجل من قبل. جرّب تسجيل الدخول")
	case errors.Is(err, services.ErrEmailNotDeliverable):
		return utils.BadRequest(c, "تعذر التحقق من هذا البريد. تأكد من كتابته")
	case err != nil:
		return utils.InternalError(c)
	}
	message := "أُنشئ حسابك. أرسلنا رسالة لتفعيل بريدك"
	if !sent {
		message = "أُنشئ حسابك، وتعذر إرسال رسالة التفعيل الآن"
	}
	return h.signIn(c, user, message)
}

func (h *Handler) registrationOpen(c *fiber.Ctx) bool {
	settings, err := h.settings.GetPublic(c.Context(), country(c))
	return err != nil || !off(settings["enable_registration"])
}

func (h *Handler) Login(c *fiber.Ctx) error {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	err := c.BodyParser(&req)
	req.Email = strings.TrimSpace(req.Email)
	if err != nil || req.Email == "" || req.Password == "" {
		return utils.BadRequest(c, "اكتب البريد وكلمة المرور")
	}
	if !emailPattern.MatchString(req.Email) {
		return utils.BadRequest(c, "اكتب بريدًا إلكترونيًا صحيحًا")
	}
	if signInLimit(c, "login", req.Email, 5, 10*time.Minute) {
		return tooMany(c, 10*time.Minute)
	}
	user, _, err := h.auth.Login(req.Email, req.Password, utils.GetClientIP(c), c.Get("User-Agent"), c.Method(), c.Path())
	switch {
	case errors.Is(err, services.ErrAccountInactive):
		return utils.UnauthorizedCode(c, "ACCOUNT_INACTIVE", "الحساب غير نشط أو محظور")
	case errors.Is(err, services.ErrInvalidCredentials):
		return utils.UnauthorizedCode(c, "INVALID_CREDENTIALS", "البريد أو كلمة المرور غير صحيحة")
	case err != nil:
		return utils.InternalError(c)
	}
	return h.signIn(c, user, "أهلًا بك")
}

func (h *Handler) ForgotPassword(c *fiber.Ctx) error {
	var req struct {
		Email string `json:"email"`
	}
	err := c.BodyParser(&req)
	req.Email = strings.TrimSpace(req.Email)
	if err != nil || !emailPattern.MatchString(req.Email) {
		return utils.BadRequest(c, "اكتب بريدًا إلكترونيًا صحيحًا")
	}
	if signInLimit(c, "forgot", req.Email, 3, time.Hour) {
		return tooMany(c, time.Hour)
	}
	if err := h.auth.ForgotPassword(req.Email); err != nil {
		logger.Warn("mobile password reset not sent", zap.Error(err))
	}
	return utils.Success(c, "إن كان البريد مسجلًا لدينا، فستصلك رسالة لإعادة تعيين كلمة المرور", nil)
}

// Refresh swaps a refresh token for a new pair.
func (h *Handler) Refresh(c *fiber.Ctx) error {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	_ = c.BodyParser(&req)
	if req.RefreshToken == "" {
		return utils.UnauthorizedCode(c, "SESSION_ENDED", "سجّل الدخول من جديد")
	}
	installation, _ := c.Locals("installation").(string)
	if limited("refresh:i:"+installation, 30, time.Minute, true) {
		return tooMany(c, time.Minute)
	}
	next, err := secret()
	if err != nil {
		return utils.InternalError(c)
	}
	user, err := h.rotate(database.DB(), req.RefreshToken, next, installation, time.Now().UTC())
	if errors.Is(err, errSession) {
		return utils.UnauthorizedCode(c, "SESSION_ENDED", "انتهت الجلسة. سجّل الدخول من جديد")
	}
	if err != nil {
		return utils.InternalError(c)
	}
	token, err := h.access(user)
	if err != nil {
		return utils.InternalError(c)
	}
	return utils.Success(c, "success", fiber.Map{"token": token, "refresh_token": next, "user": h.meItem(user)})
}

func (h *Handler) rotate(db *gorm.DB, presented, next, installation string, now time.Time) (*models.User, error) {
	digest := hash(presented)
	var row models.MobileSession
	err := db.Where("(token_hash = ? OR prev_token_hash = ?) AND revoked_at IS NULL", digest, digest).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errSession
	}
	if err != nil {
		return nil, err
	}
	stale := row.TokenHash != digest
	if row.InstallationID != installation || now.After(row.ExpiresAt) || (stale && now.Sub(row.RotatedAt) > rotationGrace) {
		// An old token after the grace period means a copy is in use somewhere.
		return nil, h.revoke(db, row.ID, now)
	}
	user, err := h.users.FindByID(uint64(row.UserID))
	if err != nil || !user.IsActive() || user.AuthVersion != row.AuthVersion {
		return nil, h.revoke(db, row.ID, now)
	}
	changes := map[string]any{"token_hash": hash(next), "expires_at": now.Add(sessionLife)}
	if !stale {
		// Repeats keep the first token and time, so the grace period cannot be extended.
		changes["prev_token_hash"], changes["rotated_at"] = digest, now
	}
	res := db.Model(&models.MobileSession{}).Where("id = ? AND token_hash = ?", row.ID, row.TokenHash).Updates(changes)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, fmt.Errorf("session changed during refresh")
	}
	return user, nil
}

func (h *Handler) revoke(db *gorm.DB, id uint, now time.Time) error {
	if err := db.Model(&models.MobileSession{}).Where("id = ?", id).Update("revoked_at", now).Error; err != nil {
		return err
	}
	return errSession
}

func (h *Handler) Logout(c *fiber.Ctx) error {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	_ = c.BodyParser(&req)
	installation, _ := c.Locals("installation").(string)
	if req.RefreshToken != "" {
		digest := hash(req.RefreshToken)
		if err := database.DB().Where("installation_id = ? AND (token_hash = ? OR prev_token_hash = ?)", installation, digest, digest).
			Delete(&models.MobileSession{}).Error; err != nil {
			return fail(c, err)
		}
	}
	if token := bearer(c); token != "" {
		if err := h.auth.Logout(token, "", nil); err != nil {
			return utils.InternalError(c)
		}
	}
	return utils.Success(c, "تم تسجيل الخروج", nil)
}

func bearer(c *fiber.Ctx) string {
	v := c.Get("Authorization")
	if !strings.HasPrefix(v, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
}

func (h *Handler) Me(c *fiber.Ctx) error {
	u, err := h.users.FindByID(uint64(me(c).ID))
	if err != nil {
		return utils.UnauthorizedCode(c, "SESSION_ENDED", "سجّل الدخول من جديد")
	}
	return utils.Success(c, "success", h.meItem(u))
}

func (h *Handler) Rename(c *fiber.Ctx) error {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.BodyParser(&req); err != nil {
		return utils.BadRequest(c, "بيانات غير صحيحة")
	}
	name := clean(req.Name)
	if n := len([]rune(name)); n < 2 || n > 80 {
		return utils.BadRequest(c, "اكتب اسمًا من حرفين إلى 80 حرفًا")
	}
	if err := h.users.UpdateFields(me(c).ID, map[string]any{"name": name}); err != nil {
		return fail(c, err)
	}
	services.InvalidateUserCache(me(c).ID)
	return h.Me(c)
}

// ResendVerification mails the activation link again.
func (h *Handler) ResendVerification(c *fiber.Ctx) error {
	// Not the cached user: the address may have been confirmed a moment ago.
	u, err := h.users.FindByID(uint64(me(c).ID))
	if err != nil {
		return fail(c, err)
	}
	switch err := h.auth.ResendVerification(u); {
	case errors.Is(err, services.ErrAlreadyVerified):
		return utils.Success(c, "بريدك مفعّل", nil)
	case errors.Is(err, services.ErrVerificationRateLimited):
		return tooMany(c, time.Minute)
	case errors.Is(err, services.ErrEmailNotDeliverable):
		return utils.BadRequest(c, "لا تصل الرسائل إلى هذا البريد. تواصل معنا لتغييره")
	case err != nil:
		return utils.InternalError(c, "تعذر إرسال رسالة التفعيل الآن")
	}
	return utils.Success(c, "أرسلنا رسالة التفعيل. تفقد البريد غير المرغوب أيضًا", nil)
}

// ---- Google and Facebook, through the phone's browser ----

// AppLogin is what a provider sign-in leaves for the app to collect.
type AppLogin struct {
	UserID    uint   `json:"user_id"`
	Challenge string `json:"challenge"`
}

func (h *Handler) collect(c *fiber.Ctx, code, verifier string) (*models.User, error) {
	if code == "" || verifier == "" {
		return nil, errSession
	}
	rdb := database.Redis()
	raw, found, err := rdb.Consume(context.Background(), rdb.Key("mobile_login", hash(code)))
	if err != nil {
		return nil, err
	}
	var login AppLogin
	if !found || json.Unmarshal([]byte(raw), &login) != nil ||
		subtle.ConstantTimeCompare([]byte(hash(verifier)), []byte(login.Challenge)) != 1 {
		return nil, errSession
	}
	user, err := h.users.FindByID(uint64(login.UserID))
	if err != nil || !user.IsActive() {
		return nil, errSession
	}
	return user, nil
}

type proof struct {
	Password  string `json:"password"`
	Code      string `json:"code"`
	Verifier  string `json:"verifier"`
	EmailCode string `json:"email_code"`
}

// Exchange ends a provider sign-in. The one-time code came through a link that
// another app could catch, so it only works with the verifier this app kept.
func (h *Handler) Exchange(c *fiber.Ctx) error {
	var req proof
	_ = c.BodyParser(&req)
	if signInLimit(c, "exchange", "", 0, 10*time.Minute) {
		return tooMany(c, 10*time.Minute)
	}
	user, err := h.collect(c, req.Code, req.Verifier)
	if errors.Is(err, errSession) {
		return utils.UnauthorizedCode(c, "LOGIN_EXPIRED", "انتهت محاولة الدخول. حاول من جديد")
	}
	if err != nil {
		return utils.InternalError(c)
	}
	return h.signIn(c, user, "أهلًا بك")
}

// ---- Account deletion ----

func deleteKey(id uint) string { return database.Redis().Key("mobile_delete", fmt.Sprint(id)) }

// DeleteCode mails a code, for members who have no password.
func (h *Handler) DeleteCode(c *fiber.Ctx) error {
	user := me(c)
	if signInLimit(c, "delcode", fmt.Sprint(user.ID), 3, time.Hour) {
		return tooMany(c, time.Hour)
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return utils.InternalError(c)
	}
	code := fmt.Sprintf("%06d", n)
	if err := database.Redis().Set(context.Background(), deleteKey(user.ID), hash(code), 15*time.Minute); err != nil {
		return utils.InternalError(c)
	}
	if DevTools(h.cfg) {
		return utils.Success(c, "رمز التجربة المحلية: "+code, nil)
	}
	body := "رمز تأكيد حذف حسابك في الإيمان التعليمي: " + code + "\nصالح 15 دقيقة. إن لم تطلب الحذف، فتجاهل هذه الرسالة وغيّر كلمة المرور."
	if err := h.mail.Send(user.Email, "رمز حذف الحساب", body, false); err != nil {
		return utils.InternalError(c, "تعذر إرسال الرمز الآن")
	}
	return utils.Success(c, "أرسلنا رمزًا إلى بريدك", nil)
}

func (h *Handler) DeleteAccount(c *fiber.Ctx) error {
	var req proof
	_ = c.BodyParser(&req)
	user, err := h.users.FindByID(uint64(me(c).ID))
	if err != nil {
		return fail(c, err)
	}
	if signInLimit(c, "delete", fmt.Sprint(user.ID), 5, 15*time.Minute) {
		return tooMany(c, 15*time.Minute)
	}
	confirmed := false
	switch {
	case req.Password != "":
		confirmed = user.CheckPassword(req.Password)
	case req.EmailCode != "":
		want, err := database.Redis().Get(context.Background(), deleteKey(user.ID))
		confirmed = err == nil && subtle.ConstantTimeCompare([]byte(want), []byte(hash(strings.TrimSpace(req.EmailCode)))) == 1
	case req.Code != "":
		again, err := h.collect(c, req.Code, req.Verifier)
		confirmed = err == nil && again.ID == user.ID
	}
	if !confirmed {
		return utils.ForbiddenCode(c, "NOT_CONFIRMED", "لم نتمكن من تأكيد أنك صاحب الحساب")
	}
	if user.IsAdmin() {
		return utils.Forbidden(c, "حسابات الإدارة تُحذف من لوحة التحكم")
	}
	if err := EraseMember(user, h.files); err != nil {
		logger.Error("mobile account deletion failed", zap.Uint("user_id", user.ID), zap.Error(err))
		return utils.InternalError(c, "تعذر حذف الحساب الآن. لم يُحذف حسابك")
	}
	_ = database.Redis().Del(context.Background(), deleteKey(user.ID))
	if token := bearer(c); token != "" {
		_ = h.auth.Logout(token, "", nil)
	}
	return utils.Success(c, "حُذف حسابك وبياناته", nil)
}

// eraseContributions removes a member's comments and reactions from one country
// database. Not every country database has both tables.
func eraseContributions(tx *gorm.DB, userID uint) error {
	hasComments := tx.Migrator().HasTable(&models.Comment{})
	if tx.Migrator().HasTable(&models.Reaction{}) {
		q := tx.Where("user_id = ?", userID)
		if hasComments {
			own := tx.Model(&models.Comment{}).Select("id").Where("user_id = ?", userID)
			q = tx.Where("user_id = ? OR comment_id IN (?)", userID, own)
		}
		if err := q.Delete(&models.Reaction{}).Error; err != nil {
			return err
		}
	}
	if !hasComments {
		return nil
	}
	return tx.Where("user_id = ?", userID).Delete(&models.Comment{}).Error
}

// EraseMember removes an account with its content and files. The site and the app
// share it, so that the account deletion page is true for both.
func EraseMember(user *models.User, files *services.FileService) error {
	if err := eraseMember(user); err != nil {
		return err
	}
	services.InvalidateUserCache(user.ID)
	if files != nil && user.ProfilePhotoPath != nil && services.IsOwnedProfilePhoto(*user.ProfilePhotoPath) {
		_ = files.Delete(*user.ProfilePhotoPath)
	}
	if err := services.RemoveTeacherWatermarkedFiles(user.ID); err != nil {
		logger.Error("marked teacher files of a deleted account remain", zap.Uint("user_id", user.ID), zap.Error(err))
	}
	return nil
}

// eraseMember removes the member's content in every country first and the account
// last, so a failure in between leaves an account that can be deleted again.
// Paid orders stay for the accounts, without the payer's name and phone.
func eraseMember(user *models.User) error {
	for _, id := range []database.CountryID{database.CountryJordan, database.CountrySaudi, database.CountryEgypt, database.CountryPalestine} {
		db := database.DBForCountry(id)
		if db.Error != nil {
			return fmt.Errorf("country %s unavailable", database.CountryCode(id))
		}
		err := db.Transaction(func(tx *gorm.DB) error { return eraseContributions(tx, user.ID) })
		if err != nil {
			return err
		}
	}
	return database.DB().Transaction(func(tx *gorm.DB) error { return eraseAccount(tx, user.ID) })
}

// eraseAccount removes the account and what belongs to it from the main database.
func eraseAccount(tx *gorm.DB, userID uint) error {
	steps := []struct {
		model any
		where string
	}{
		{&models.MobileSession{}, "user_id = @id"},
		{&models.CommentReport{}, "reporter_id = @id"},
		{&models.UserBlock{}, "user_id = @id OR blocked_id = @id"},
		{&models.PushToken{}, "user_id = @id"},
		{&models.TeacherDevice{}, "user_id = @id"},
		{&models.TeacherLibraryItem{}, "user_id = @id"},
		{&models.TeacherAIGeneration{}, "user_id = @id"},
		{&models.TeacherPremiumDownload{}, "user_id = @id"},
		{&models.TeacherNotification{}, "user_id = @id"},
		{&models.TeacherExpiryNotification{}, "user_id = @id"},
		{&models.TeacherProfile{}, "user_id = @id"},
		{&models.EmailVerificationReminder{}, "user_id = @id"},
		{&models.Notification{}, "notifiable_id = @id"},
		{&models.Message{}, "sender_id = @id"},
		{&models.ModelHasRole{}, "model_id = @id"},
		{&models.ModelHasPermission{}, "model_id = @id"},
	}
	for _, s := range steps {
		if !tx.Migrator().HasTable(s.model) {
			continue
		}
		if err := tx.Where(s.where, map[string]any{"id": userID}).Delete(s.model).Error; err != nil {
			return err
		}
	}
	if tx.Migrator().HasTable(&models.SubscriptionOrder{}) {
		if err := tx.Model(&models.SubscriptionOrder{}).Where("user_id = ?", userID).Updates(map[string]any{"payer_name": "", "phone": ""}).Error; err != nil {
			return err
		}
	}
	return tx.Delete(&models.User{}, userID).Error
}

// ReturnAllowed limits where a provider sign-in may hand its code. Only the
// installed app in production; also Expo and the local preview while developing.
func ReturnAllowed(raw string, dev bool) bool {
	if raw == "imanjo://auth" {
		return true
	}
	if !dev {
		return false
	}
	return strings.HasPrefix(raw, "exp://") || strings.HasPrefix(raw, "http://localhost:"+envOr("MOBILE_DEV_WEB_PORT", "8081")+"/")
}
