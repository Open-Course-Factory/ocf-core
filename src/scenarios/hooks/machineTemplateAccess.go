package scenarioHooks

import (
	"soli/formations/src/auth/access"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// readableMachineTemplates is the one rule for who reads a machine template:
// a public one, or one of an organization where the user authors labs. A
// learner of that organization does not: a template's setup script may hold
// the answers to the labs running on it. Administrators read every one, and
// never reach here.
func readableMachineTemplates(db *gorm.DB, userID string) *gorm.DB {
	authoringOrgs := db.Model(&orgModels.OrganizationMember{}).Select("organization_id").
		Where("user_id = ? AND is_active = ? AND role IN ?", userID, true, access.RolesAtLeast(access.RoleMinimumForClassrooms))
	return db.Model(&models.MachineTemplate{}).
		Where("is_public = ? OR organization_id IN (?)", true, authoringOrgs)
}

// ReadableMachineTemplateIDs lists the templates userID may read.
func ReadableMachineTemplateIDs(db *gorm.DB, userID string) ([]string, error) {
	ids := []string{}
	err := readableMachineTemplates(db, userID).Pluck("machine_templates.id", &ids).Error
	return ids, err
}
