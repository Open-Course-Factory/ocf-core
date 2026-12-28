package scenarioHooks

import (
	"fmt"

	auditModels "soli/formations/src/audit/models"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
	ttServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScenarioMachineTemplateHook handles the machine side of a scenario PATCH.
// It points the lab at another template only when the lab may run on it
// (requireTemplateTheLabMayRunOn). It keeps a lab moved to another
// organization off the template private to the one it left
// (keepMachinesInOrganization). It writes the machine fields to the lab's
// template, where they live, and takes them out of the scenario's own
// update: the API still edits a lab's own machine through the lab. A
// template other labs share is edited on the template, never through one lab.
//
// The template write and the scenario UPDATE that follows are not one
// transaction: the hook context carries no transaction to share. A failed
// scenario UPDATE leaves the machine edit in place.
type ScenarioMachineTemplateHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func NewScenarioMachineTemplateHook(db *gorm.DB) hooks.Hook {
	return &ScenarioMachineTemplateHook{
		db: db,
		BaseHook: hooks.BaseHook{
			Name:       "scenario_machine_template",
			EntityName: "Scenario",
			HookTypes:  []hooks.HookType{hooks.BeforeUpdate},
			Enabled:    true,
			Priority:   1000, // runs last: it writes, so every check comes first
		},
	}
}

func (h *ScenarioMachineTemplateHook) Execute(ctx *hooks.HookContext) error {
	updates, ok := ctx.NewEntity.(map[string]any)
	if !ok {
		return nil
	}
	machine := models.TakeMachineTemplateUpdates(updates)
	templateID, repointed := updates[mainMachineTemplateKey]
	delete(updates, mainMachineTemplateKey)
	newOrg, movesOrg := updates["organization_id"].(uuid.UUID)
	if !repointed && !movesOrg && len(machine) == 0 {
		return nil
	}
	old, ok := ctx.OldEntity.(*models.Scenario)
	if !ok {
		return fmt.Errorf("scenario machine update: expected the scenario before the update, got %T", ctx.OldEntity)
	}
	// Every check below is about the lab as it will be after the edit.
	lab := *old
	if policy, sets := updates["machine"].(string); sets {
		lab.Machine = policy
	}
	if movesOrg {
		lab.OrganizationID = &newOrg
	}
	if repointed {
		if len(machine) > 0 {
			return entityErrors.NewValidationError(mainMachineTemplateKey,
				"Pick another machine template or change this one's machine, not both at once")
		}
		if err := h.repointMainMachine(ctx, &lab, templateID); err != nil {
			return err
		}
	}
	if movesOrg {
		if err := h.keepMachinesInOrganization(ctx.UserID, &lab); err != nil {
			return err
		}
	}
	if len(machine) == 0 {
		return nil
	}
	if err := h.refuseSharedTemplate(&lab); err != nil {
		return err
	}
	return h.writeLabsOwnMachine(ctx, &lab, machine)
}

// writeLabsOwnMachine writes the machine edit to the template of the lab's
// main machine, which only this lab runs on (refuseSharedTemplate), unless a
// browser run of the lab could not run the edited machine, and records it when
// it changes the machine.
func (h *ScenarioMachineTemplateHook) writeLabsOwnMachine(ctx *hooks.HookContext, lab *models.Scenario, machine map[string]any) error {
	templateID, err := models.MainMachineTemplateID(h.db, lab.ID)
	if err != nil {
		return err
	}
	var template models.MachineTemplate
	if err := h.db.Preload("CompatibleInstanceTypes").First(&template, "id = ?", templateID).Error; err != nil {
		return err
	}
	edited, err := template.WithEdit(machine)
	changes := err != nil || !template.SameAs(edited)
	if err == nil {
		runsEdited := func(network models.LabNetwork) models.LabNetwork { return network.RunningTemplate(&edited) }
		if err := RequireBrowserRunsLabsAfter(h.db, []models.Scenario{*lab}, runsEdited); err != nil {
			return err
		}
	}
	if err := models.UpdateScenarioTemplate(h.db, lab, machine); err != nil {
		return err
	}
	if !changes {
		return nil
	}
	return auditTemplateChange(h.db, auditModels.AuditEventMachineTemplateAppliedToLabs, ctx.UserID, &template, template.OrganizationID,
		templateAuditDetails{LabIDs: []uuid.UUID{lab.ID}})
}

// keepMachinesInOrganization keeps every machine of a lab moved to another
// organization off a template private to the one it left
// (keepMachineInOrganization), for userID.
func (h *ScenarioMachineTemplateHook) keepMachinesInOrganization(userID string, lab *models.Scenario) error {
	var machines []models.ScenarioMachine
	if err := h.db.Preload("MachineTemplate").Where("scenario_id = ?", lab.ID).Find(&machines).Error; err != nil {
		return err
	}
	for _, machine := range machines {
		if err := h.keepMachineInOrganization(userID, lab, machine); err != nil {
			return err
		}
	}
	return nil
}

// keepMachineInOrganization keeps one machine of the moved lab off a
// template private to the organization it left: the lab's own template, which
// no other lab runs on, moves with it; a template it shares gets left to the
// others, and the machine gets a copy of its own in the new organization,
// which the audit trail records as the machine moving to it.
func (h *ScenarioMachineTemplateHook) keepMachineInOrganization(userID string, lab *models.Scenario, machine models.ScenarioMachine) error {
	template := machine.MachineTemplate
	if template == nil {
		return fmt.Errorf("machine %s: %w", machine.Name, models.ErrMachineTemplateNotLoaded)
	}
	if template.UsableIn(lab.OrganizationID) {
		return nil
	}
	shared, err := models.TemplateSharedBeyond(h.db, template.ID, lab.ID)
	if err != nil {
		return err
	}
	if template.LabOwned && !shared {
		return h.db.Model(template).Update("organization_id", lab.OrganizationID).Error
	}
	ownID, err := models.GiveMachineItsOwnTemplate(h.db, lab, machine)
	if err != nil {
		return err
	}
	return auditMachineMoved(h.db, userID, lab, machine.Name, machine.MachineTemplateID, ownID)
}

// mainMachineTemplateKey is the lab edit field naming its main machine's
// template. It is not a scenarios column: the main machine holds it.
const mainMachineTemplateKey = "machine_template_id"

// repointMainMachine runs the lab's main machine on another template, one the
// lab may run on (RequireTemplateTheLabMayRunOn).
func (h *ScenarioMachineTemplateHook) repointMainMachine(ctx *hooks.HookContext, lab *models.Scenario, value any) error {
	templateID, ok := value.(uuid.UUID)
	if !ok {
		return entityErrors.NewValidationError(mainMachineTemplateKey, fmt.Sprintf("%v is not a machine template id", value))
	}
	if err := RequireTemplateTheLabMayRunOn(h.db, ctx, lab, templateID); err != nil {
		return err
	}
	var template models.MachineTemplate
	if err := h.db.Preload("CompatibleInstanceTypes").First(&template, "id = ?", templateID).Error; err != nil {
		return err
	}
	keepsCables := func(network models.LabNetwork) models.LabNetwork { return network.WithMainMachineOn(&template) }
	if err := RequireLabNetworksSoundAfter(h.db, []models.Scenario{*lab}, keepsCables); err != nil {
		return err
	}
	var main models.ScenarioMachine
	if err := h.db.Where(map[string]any{"scenario_id": lab.ID, "order": models.MainMachineOrder}).First(&main).Error; err != nil {
		return err
	}
	if err := h.db.Model(&models.ScenarioMachine{}).Where("id = ?", main.ID).Update("machine_template_id", templateID).Error; err != nil {
		return err
	}
	return auditMachineMoved(h.db, ctx.UserID, lab, main.Name, main.MachineTemplateID, templateID)
}

// RequireTemplateTheLabMayRunOn lets a machine of the lab (its main one through
// the lab PATCH, any through the machine routes) move to another template only
// for an editor who may author templates in the lab's organization
// (CanAuthorMachineTemplates, the front picker's gate too), to a template
// they can read, of the lab's organization or public, and not frozen: a
// frozen version is only reached by freezing.
func RequireTemplateTheLabMayRunOn(db *gorm.DB, ctx *hooks.HookContext, lab *models.Scenario, templateID uuid.UUID) error {
	if !ttServices.MachineTemplatesEnabled(db) {
		return entityErrors.NewForbiddenError("Machine templates are switched off on this platform")
	}
	if !ttServices.CanAuthorMachineTemplates(db, ctx.UserID, ctx.UserRoles, lab.OrganizationID) {
		return entityErrors.NewForbiddenError("Picking a machine template takes the right to author them in the lab's organization: a teacher role and a plan that includes machine templates")
	}
	readable, err := CanReadMachineTemplate(db, ctx.UserID, ctx.UserRoles, templateID)
	if err != nil {
		return err
	}
	var template models.MachineTemplate
	if readable {
		if err := db.Select("id", "organization_id", "is_public", "frozen_at").First(&template, "id = ?", templateID).Error; err != nil {
			return err
		}
	}
	labMayRunOnIt := readable && template.UsableIn(lab.OrganizationID)
	if !labMayRunOnIt {
		return entityErrors.NewForbiddenError("This lab may only run on a machine template of its organization, or a public one")
	}
	if template.FrozenAt != nil {
		return entityErrors.NewValidationError(mainMachineTemplateKey, "A frozen machine template keeps the labs that ran on it: pick a live one")
	}
	return refuseAnotherLabsOwnTemplate(db, lab, template.ID)
}

// refuseAnotherLabsOwnTemplate refuses what is left of the rule once the
// organization and the freeze are checked (models.TemplatesALabMayRunOn): a
// template another lab owns, live or gone. That is the other lab's machine,
// which its teacher alone edits (CanManageMachineTemplate), and through this
// lab anyone who edits it would. Promoting it puts it in the library.
func refuseAnotherLabsOwnTemplate(db *gorm.DB, lab *models.Scenario, templateID uuid.UUID) error {
	var usable int64
	if err := models.TemplatesALabMayRunOn(db, lab).Where("machine_templates.id = ?", templateID).Count(&usable).Error; err != nil {
		return err
	}
	if usable == 0 {
		return entityErrors.NewForbiddenError("This machine template is another lab's own machine: copy it into a template of your own to run your lab on it")
	}
	return nil
}

// refuseSharedTemplate refuses a machine edit through the lab when the lab's
// template is shared (models.TemplateSharedBeyond): their authors would get
// the change without the warning the template editor shows.
func (h *ScenarioMachineTemplateHook) refuseSharedTemplate(scenario *models.Scenario) error {
	templateID, err := models.MainMachineTemplateID(h.db, scenario.ID)
	if err != nil {
		return err
	}
	shared, err := models.TemplateSharedBeyond(h.db, templateID, scenario.ID)
	if err != nil {
		return err
	}
	if shared {
		return entityErrors.NewConflictError("This lab runs on a shared machine template: change the machine on the template, or copy it")
	}
	return nil
}
