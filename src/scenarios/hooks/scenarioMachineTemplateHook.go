package scenarioHooks

import (
	"fmt"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
	ttServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScenarioMachineTemplateHook handles the machine side of a scenario PATCH.
// It points the lab at another template only when its author can read that
// one. It writes the machine fields to the lab's template, where they live,
// and takes them out of the scenario's own update: the API still edits a
// lab's own machine through the lab. A template other labs share is edited
// on the template, never through one lab.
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
	if !repointed && len(machine) == 0 {
		return nil
	}
	scenario, ok := ctx.OldEntity.(*models.Scenario)
	if !ok {
		return fmt.Errorf("scenario machine update: expected the scenario before the update, got %T", ctx.OldEntity)
	}
	if repointed {
		if len(machine) > 0 {
			return entityErrors.NewValidationError(mainMachineTemplateKey,
				"Pick another machine template or change this one's machine, not both at once")
		}
		return h.repointMainMachine(ctx, scenario, templateID)
	}
	if err := h.refuseSharedTemplate(scenario); err != nil {
		return err
	}
	return models.UpdateScenarioTemplate(h.db, scenario, machine)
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
	return h.db.Model(&models.ScenarioMachine{}).
		Where(map[string]any{"scenario_id": lab.ID, "order": models.MainMachineOrder}).
		Update("machine_template_id", templateID).Error
}

// RequireTemplateTheLabMayRunOn lets a machine of the lab (its main one through
// the lab PATCH, any through the machine routes) move to another template only
// while the platform switch is on, to a template its editor can read, of the
// lab's organization or public, and not frozen: a frozen version is only
// reached by freezing.
func RequireTemplateTheLabMayRunOn(db *gorm.DB, ctx *hooks.HookContext, lab *models.Scenario, templateID uuid.UUID) error {
	if !ttServices.MachineTemplatesEnabled(db) {
		return entityErrors.NewForbiddenError("Machine templates are switched off on this platform")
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
	labMayRunOnIt := readable && (template.IsPublic || sameOrganization(template.OrganizationID, lab.OrganizationID))
	if !labMayRunOnIt {
		return entityErrors.NewForbiddenError("This lab may only run on a machine template of its organization, or a public one")
	}
	if template.FrozenAt != nil {
		return entityErrors.NewValidationError(mainMachineTemplateKey, "A frozen machine template keeps the labs that ran on it: pick a live one")
	}
	return nil
}

// sameOrganization says a and b name the same organization, or both none
// (a platform lab on a platform template).
func sameOrganization(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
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
