package scenarioHooks

import (
	"slices"

	"soli/formations/src/auth/access"
	"soli/formations/src/scenarios/models"
	ttServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// TemplateRights is what a caller may do with a template, as its read shows.
type TemplateRights struct {
	// Manage: CanManageMachineTemplate.
	Manage bool
	// ApplyToAll: CanApplyEditToAllLabs.
	ApplyToAll bool
	// ReadsScripts: ReadsTemplateScripts, for the template's script owner
	// (ScriptOwnerOrganization).
	ReadsScripts bool
}

// MachineTemplateRightsOf answers TemplateRights for a page of templates:
// the manage rule once for the page, then one query for the organizations
// the caller manages and one for those where they author labs.
func MachineTemplateRightsOf(db *gorm.DB, caller access.Caller, templates []*models.MachineTemplate) ([]TemplateRights, error) {
	manage, err := manageable(db, caller, templates)
	if err != nil {
		return nil, err
	}
	applyToAll, err := appliableToAllLabs(db, caller, templates, manage)
	if err != nil {
		return nil, err
	}
	readsScripts, err := scriptReader(db, caller)
	if err != nil {
		return nil, err
	}
	rights := make([]TemplateRights, len(templates))
	for i, template := range templates {
		rights[i] = TemplateRights{Manage: manage[i], ApplyToAll: applyToAll[i], ReadsScripts: readsScripts(ScriptOwnerOrganization(template))}
	}
	return rights, nil
}

// manageable is CanManageMachineTemplate for a page: MachineTemplateManagers,
// while the platform switch is on, which refuses administrators too.
func manageable(db *gorm.DB, caller access.Caller, templates []*models.MachineTemplate) ([]bool, error) {
	if !ttServices.MachineTemplatesEnabled(db) {
		return make([]bool, len(templates)), nil
	}
	rows := make([]any, len(templates))
	for i, template := range templates {
		rows[i] = template
	}
	return access.AdmitsIn(db, MachineTemplateManagers, caller, rows)
}

// appliableToAllLabs is CanApplyEditToAllLabs for a page, given who may
// manage each template: anyone for a lab's own template, which runs under
// that lab only; otherwise a manager or owner of its organization, or an
// administrator.
func appliableToAllLabs(db *gorm.DB, caller access.Caller, templates []*models.MachineTemplate, manage []bool) ([]bool, error) {
	var managed []uuid.UUID
	if !access.IsAdmin(caller.Roles) && caller.UserID != "" {
		if err := access.OrganizationsWhereRoleAtLeast(db, caller.UserID, access.RoleManager).Pluck("om.organization_id", &managed).Error; err != nil {
			return nil, err
		}
	}
	applyToAll := make([]bool, len(templates))
	for i, template := range templates {
		managesOrg := template.OrganizationID != nil && slices.Contains(managed, *template.OrganizationID)
		applyToAll[i] = manage[i] && (template.LabOwned || access.IsAdmin(caller.Roles) || managesOrg)
	}
	return applyToAll, nil
}

// scriptReader answers ReadsTemplateScripts for any organization, from one
// query: an administrator reads every script; others those of the
// organizations where they author labs, or, for a template of none, any.
func scriptReader(db *gorm.DB, caller access.Caller) (func(orgID *uuid.UUID) bool, error) {
	if access.IsAdmin(caller.Roles) {
		return func(*uuid.UUID) bool { return true }, nil
	}
	var authoring []uuid.UUID
	if caller.UserID != "" {
		if err := access.OrganizationsWhereRoleAtLeast(db, caller.UserID, access.RoleMinimumForClassrooms).Pluck("om.organization_id", &authoring).Error; err != nil {
			return nil, err
		}
	}
	return func(orgID *uuid.UUID) bool {
		if orgID == nil {
			return len(authoring) > 0
		}
		return slices.Contains(authoring, *orgID)
	}, nil
}

// ScriptOwnerOrganization is the organization whose authors read the
// template's script: its own, or none for a public one, which every
// organization's authors copy.
func ScriptOwnerOrganization(template *models.MachineTemplate) *uuid.UUID {
	if template.IsPublic {
		return nil
	}
	return template.OrganizationID
}
