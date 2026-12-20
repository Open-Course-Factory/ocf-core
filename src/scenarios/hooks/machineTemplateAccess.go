package scenarioHooks

import (
	"soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	sqldb "soli/formations/src/db"
	"soli/formations/src/scenarios/models"
	ttServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MachineTemplateReaders is the one rule for who reads a machine template:
// a logged-in user, for a public one or one of an organization where they
// author labs. A learner of that organization does not: a template's setup
// script may hold the answers to the labs running on it. Administrators read
// every one.
var MachineTemplateReaders = rules.AllOf(rules.AnyMember(), rules.AnyOf(
	rules.Flag("IsPublic"),
	rules.OrgRoleAtLeast("OrganizationID", access.RoleMinimumForClassrooms),
))

// MachineTemplateCreators is who may create a template, through the generic
// POST or the organization's route, which sets the organization from its
// path: one who authors templates in its organization
// (MachineTemplateAuthors), which a template of none never passes; and not a
// public one, which only administrators publish, nor the machines menu's
// showcase (ServerTrial), which only administrators choose.
var MachineTemplateCreators = rules.AllOf(
	rules.Not(rules.Flag("IsPublic")),
	rules.Not(rules.Flag("ServerTrial")),
	ttServices.MachineTemplateAuthors,
)

// MachineTemplateManagers is who may edit a template (CanManageMachineTemplate):
// MachineTemplateCreators, for a public one too, which other organizations'
// labs run on, its own teachers copy it instead; and for a lab's own
// template, one who may edit its labs (labOwnedFollowsItsLabs).
var MachineTemplateManagers = rules.AllOf(MachineTemplateCreators, labOwnedFollowsItsLabs{})

// MachineTemplateDeleters is MachineTemplateManagers, and for a lab's own
// template, which no lab may run on when it is deleted, a manager of its
// organization: its author may still edit or promote it.
var MachineTemplateDeleters = rules.AllOf(MachineTemplateManagers, rules.AnyOf(
	rules.Not(rules.Flag("LabOwned")),
	rules.OrgRoleAtLeast("OrganizationID", access.RoleManager),
))

func readableMachineTemplates(db *gorm.DB, userID string) *gorm.DB {
	return access.ScopeFor(MachineTemplateReaders, db.Model(&models.MachineTemplate{}), access.Caller{UserID: userID})
}

// ReadsTemplateScripts is whether the reader of a template sees its setup
// script and its builds' output, which may hold the answers to the labs
// running on it: an administrator, or one who authors labs in its
// organization, or in any organization for a template of none.
func ReadsTemplateScripts(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID) bool {
	reads, err := scriptReader(db, access.Caller{UserID: userID, Roles: roles})
	return err == nil && reads(orgID)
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
// template: MachineTemplateManagers, whose platform switch refuses
// administrators too.
func CanManageMachineTemplate(db *gorm.DB, userID string, roles []string, template *models.MachineTemplate) bool {
	manage, err := manageable(db, access.Caller{UserID: userID, Roles: roles}, []*models.MachineTemplate{template})
	return err == nil && manage[0]
}

// labOwnedFollowsItsLabs admits on a lab's own template one who may edit
// every lab running on it (managesItsLabs), and on any other template
// everyone. It only guards writes: its Scope keeps the library templates,
// which no read asks.
type labOwnedFollowsItsLabs struct{}

func (labOwnedFollowsItsLabs) AdmitsMembers() bool { return true }

func (labOwnedFollowsItsLabs) AdmitsAnonymous() bool { return false }

func (labOwnedFollowsItsLabs) Describe() access.AccessRule {
	return access.AccessRule{Type: access.EntityOwner, Description: "for a lab's own template, one who may edit its labs"}
}

func (labOwnedFollowsItsLabs) Scope(q *gorm.DB, _ access.Caller) *gorm.DB {
	return q.Where("machine_templates.lab_owned = ?", false)
}

func (r labOwnedFollowsItsLabs) Allows(caller access.Caller, rows []any) ([]bool, error) {
	return r.AllowsIn(sqldb.DB, caller, rows)
}

func (labOwnedFollowsItsLabs) AllowsIn(db *gorm.DB, caller access.Caller, rows []any) ([]bool, error) {
	allowed := make([]bool, len(rows))
	for i, row := range rows {
		template, ok := row.(*models.MachineTemplate)
		allowed[i] = ok && (!template.LabOwned || managesItsLabs(db, caller.UserID, template))
	}
	return allowed, nil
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
	caller, templates := access.Caller{UserID: userID, Roles: roles}, []*models.MachineTemplate{template}
	manage, err := manageable(db, caller, templates)
	if err != nil {
		return false
	}
	applyToAll, err := appliableToAllLabs(db, caller, templates, manage)
	return err == nil && applyToAll[0]
}

// StartableMachineTemplates is the one rule for the templates userID may
// start a session of in orgID (nil: a personal session): those usable there
// (models.TemplatesUsableIn) and in the library (no lab's own), public ones
// only for one who does not author templates there (CanAuthorMachineTemplates). A
// library template's disk is the starting state of the labs running on it,
// so a learner starts none of their organization's. None while the
// platform's machine templates are switched off, and no desktop one while
// its desktop is (LocalMachineDesktopEnabled): its machine would open a
// terminal. Labs already on such a template keep running.
func StartableMachineTemplates(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID) *gorm.DB {
	templates := models.TemplatesUsableIn(db, orgID).Where("machine_templates.lab_owned = ?", false)
	if !ttServices.MachineTemplatesEnabled(db) {
		return templates.Where("1 = 0")
	}
	if !ttServices.LocalMachineDesktopEnabled(db) {
		templates = templates.Where("COALESCE(machine_templates.machine_display, '') <> ?", models.ScenarioMachineDisplayDesktop)
	}
	if !ttServices.CanAuthorMachineTemplates(db, userID, roles, orgID) {
		return templates.Where("machine_templates.is_public = ?", true)
	}
	return templates
}
