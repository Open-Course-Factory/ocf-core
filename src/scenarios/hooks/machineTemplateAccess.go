package scenarioHooks

import (
	"soli/formations/src/auth/access"
	"soli/formations/src/scenarios/models"
	ttServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// readableMachineTemplates is the one rule for who reads a machine template:
// a public one, or one of an organization where the user authors labs. A
// learner of that organization does not: a template's setup script may hold
// the answers to the labs running on it. Administrators read every one, and
// never reach here.
func readableMachineTemplates(db *gorm.DB, userID string) *gorm.DB {
	authoringOrgs := access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleMinimumForClassrooms)
	return db.Model(&models.MachineTemplate{}).
		Where("is_public = ? OR organization_id IN (?)", true, authoringOrgs)
}

// ReadableMachineTemplateIDs lists the templates userID may read.
func ReadableMachineTemplateIDs(db *gorm.DB, userID string) ([]string, error) {
	ids := []string{}
	err := readableMachineTemplates(db, userID).Pluck("machine_templates.id", &ids).Error
	return ids, err
}

// CanReadMachineTemplate says whether the caller may read the template: an
// administrator, or the rule of readableMachineTemplates.
func CanReadMachineTemplate(db *gorm.DB, userID string, roles []string, templateID uuid.UUID) (bool, error) {
	if access.IsAdmin(roles) {
		return true, nil
	}
	var count int64
	err := readableMachineTemplates(db, userID).Where("machine_templates.id = ?", templateID).Count(&count).Error
	return count > 0, err
}

// CanManageMachineTemplate is whether the caller may edit or delete the
// template: CanAuthorMachineTemplates in its organization, and, for a public
// template, which other organizations' labs run on, a platform administrator
// only. Its own teachers copy it instead.
func CanManageMachineTemplate(db *gorm.DB, userID string, roles []string, template *models.MachineTemplate) bool {
	if template.IsPublic && !access.IsAdmin(roles) {
		return false
	}
	return ttServices.CanAuthorMachineTemplates(db, userID, roles, template.OrganizationID)
}
