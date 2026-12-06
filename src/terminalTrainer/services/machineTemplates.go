package services

import (
	"soli/formations/src/auth/access"
	configRepositories "soli/formations/src/configuration/repositories"
	paymentServices "soli/formations/src/payment/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MachineTemplatesFeatureKey is the platform switch for authoring machine
// templates. Running a lab never depends on it.
const MachineTemplatesFeatureKey = "machine_templates"

// MachineTemplatesEnabled reads the platform switch, failing closed like
// LocalMachinesEnabled.
func MachineTemplatesEnabled(db *gorm.DB) bool {
	feature, err := configRepositories.NewFeatureRepository(db).GetFeatureByKey(MachineTemplatesFeatureKey)
	return err == nil && feature.Enabled
}

// CanAuthorMachineTemplates is the one answer to "may this user create, edit,
// delete or test-boot machine templates in this organization": the platform
// switch on, and either a platform administrator or a member ranking at least
// the role that authors labs there whose plan in that organization allows it.
// A nil organization is the platform's own: administrators only. Every
// authoring path asks it; none restates a part of it.
func CanAuthorMachineTemplates(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID) bool {
	if !MachineTemplatesEnabled(db) {
		return false
	}
	if access.IsAdmin(roles) {
		return true
	}
	return orgID != nil && authorsLabsIn(db, userID, *orgID) && planAllowsMachineTemplates(db, userID, *orgID)
}

// authorsLabsIn says userID is an active member of orgID with the role that
// creates labs there (the OrgRole rule of POST /organizations/:id/scenarios).
// AuthorsMachineTemplatesSomewhere is CanAuthorMachineTemplates in at least
// one of the user's organizations: whether the template pages are theirs at
// all.
func AuthorsMachineTemplatesSomewhere(db *gorm.DB, userID string, roles []string) bool {
	if access.IsAdmin(roles) {
		return CanAuthorMachineTemplates(db, userID, roles, nil)
	}
	var orgIDs []uuid.UUID
	if err := access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleMinimumForClassrooms).Pluck("om.organization_id", &orgIDs).Error; err != nil {
		return false
	}
	for i := range orgIDs {
		if CanAuthorMachineTemplates(db, userID, roles, &orgIDs[i]) {
			return true
		}
	}
	return false
}

func authorsLabsIn(db *gorm.DB, userID string, orgID uuid.UUID) bool {
	allowed, err := access.NewGormMembershipChecker(db).CheckOrgRole(orgID.String(), userID, access.RoleMinimumForClassrooms)
	return err == nil && allowed
}

func planAllowsMachineTemplates(db *gorm.DB, userID string, orgID uuid.UUID) bool {
	result, err := paymentServices.NewEffectivePlanService(db).GetUserEffectivePlan(userID, &orgID)
	return err == nil && result != nil && result.Plan != nil && result.Plan.MachineTemplatesEnabled
}
