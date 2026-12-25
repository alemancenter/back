package services

import (
	"testing"

	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/repositories"
)

type premiumRepo struct {
	repositories.TeacherSubscriptionRepository
	values map[string]interface{}
}

func (r *premiumRepo) AdminUpdateTeacherPremiumFile(_ database.CountryID, _ uint, values map[string]interface{}) (*models.TeacherPremiumFile, error) {
	r.values = values
	return &models.TeacherPremiumFile{}, nil
}

func TestTogglingPremiumFileTouchesOnlyItsStatus(t *testing.T) {
	repo := &premiumRepo{}
	svc := &teacherSubscriptionService{repo: repo}
	if _, err := svc.AdminSetPremiumVaultFileActive(1, 7, false, 2); err != nil {
		t.Fatal(err)
	}
	if len(repo.values) != 2 || repo.values["is_active"] != false || repo.values["updated_by"] != uint(2) {
		t.Fatalf("unexpected columns written: %v", repo.values)
	}
}
