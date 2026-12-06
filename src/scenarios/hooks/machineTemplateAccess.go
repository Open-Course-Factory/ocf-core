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

// ReadsTemplateScripts is whether the reader of a template sees its setup
// script and its builds' output, which may hold the answers to the labs
// running on it: an administrator, or one who authors labs in its
// organization, or in any organization for a template of none.
func ReadsTemplateScripts(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID) bool {
	if access.IsAdmin(roles) {
		return true
	}
	authoringOrgs := access.OrganizationsWhereRoleAtLeast(db, userID, access.RoleMinimumForClassrooms)
	if orgID != nil {
		authoringOrgs = authoringOrgs.Where("om.organization_id = ?", *orgID)
	}
	var count int64
	return authoringOrgs.Count(&count).Error == nil && count > 0
}

// CanReadMachineTemplate says whether the template exists and the caller may
// read it: an administrator any, others by readableMachineTemplates.
func CanReadMachineTemplate(db *gorm.DB, userID string, roles []string, templateID uuid.UUID) (bool, error) {
	templates := db.Model(&models.MachineTemplate{})
	if !access.IsAdmin(roles) {
		templates = readableMachineTemplates(db, userID)
	}
	var count int64
	err := templates.Where("machine_templates.id = ?", templateID).Count(&count).Error
	return count > 0, err
}

// CanManageMachineTemplate is whether the caller may edit or delete the
// template: CanAuthorMachineTemplates in its organization; for a public
// template, which other organizations' labs run on, a platform administrator
// only (its own teachers copy it instead); and for a lab's own template, also
// the right to edit its lab (managesItsLabs).
func CanManageMachineTemplate(db *gorm.DB, userID string, roles []string, template *models.MachineTemplate) bool {
	if template.IsPublic && !access.IsAdmin(roles) {
		return false
	}
	if !ttServices.CanAuthorMachineTemplates(db, userID, roles, template.OrganizationID) {
		return false
	}
	if !template.LabOwned || access.IsAdmin(roles) {
		return true
	}
	return managesItsLabs(db, userID, template)
}

// managesItsLabs says userID may edit (CanManageScenario) every live lab
// running on the template: a lab's own template follows its lab, so a
// teacher who runs a colleague's lab never rewrites its machine. Editing it
// changes every one of them; a frozen copy may serve several. One no lab
// runs on any more is unused: it follows the rule its lab followed, applied
// to itself, its author or a manager of its organization.
func managesItsLabs(db *gorm.DB, userID string, template *models.MachineTemplate) bool {
	if template.ID == uuid.Nil {
		return false // no template to find the labs of
	}
	var labs []models.Scenario
	if err := models.LabsRunningOn(db, template.ID).Select("scenarios.id", "scenarios.created_by_id", "scenarios.organization_id").Find(&labs).Error; err != nil {
		return false
	}
	if len(labs) == 0 {
		labs = []models.Scenario{{CreatedByID: template.CreatedByID, OrganizationID: template.OrganizationID}}
	}
	for i := range labs {
		if manages, err := CanManageScenario(db, nil, &labs[i], userID); err != nil || !manages {
			return false
		}
	}
	return true
}

// CanApplyEditToAllLabs is whether the caller may edit the template under
// every lab running on it (MachineTemplateEditModeAll), being one who may
// manage it: anyone for a lab's own template, which runs under that lab only;
// otherwise a manager or owner of its organization, or an administrator.
// The labs on a shared template may be other trainers' classes; a teacher
// freezes the current version for them, or saves a new template.
func CanApplyEditToAllLabs(db *gorm.DB, userID string, roles []string, template *models.MachineTemplate) bool {
	if !CanManageMachineTemplate(db, userID, roles, template) {
		return false
	}
	if template.LabOwned || access.IsAdmin(roles) {
		return true
	}
	if template.OrganizationID == nil {
		return false
	}
	managesOrg, err := access.NewGormMembershipChecker(db).CheckOrgRole(template.OrganizationID.String(), userID, access.RoleManager)
	return err == nil && managesOrg
}

// StartableMachineTemplates is the one rule for the templates userID may
// start a session of in orgID (nil: a personal session): library templates
// only (models.InTheLibrary), public ones for everyone, and those of orgID
// too for one who authors templates there (CanAuthorMachineTemplates). A
// library template's disk is the starting state of the labs running on it,
// so a learner starts none of their organization's. None while the
// platform's machine templates are switched off.
func StartableMachineTemplates(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID) *gorm.DB {
	templates := db.Model(&models.MachineTemplate{}).Where(models.InTheLibrary, false)
	if !ttServices.MachineTemplatesEnabled(db) {
		return templates.Where("1 = 0")
	}
	if !ttServices.CanAuthorMachineTemplates(db, userID, roles, orgID) {
		return templates.Where("machine_templates.is_public = ?", true)
	}
	if orgID == nil {
		return templates.Where("machine_templates.is_public = ? OR machine_templates.organization_id IS NULL", true)
	}
	return templates.Where("machine_templates.is_public = ? OR machine_templates.organization_id = ?", true, *orgID)
}
