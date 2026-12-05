package scenarioHooks

import (
	"fmt"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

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
	if templateID, repointed := updates["machine_template_id"]; repointed {
		if len(machine) > 0 {
			return entityErrors.NewValidationError("machine_template_id",
				"Pick another machine template or change this one's machine, not both at once")
		}
		return h.requireReadableTemplate(ctx, templateID)
	}
	if len(machine) == 0 {
		return nil
	}
	scenario, ok := ctx.OldEntity.(*models.Scenario)
	if !ok {
		return fmt.Errorf("scenario machine update: expected the scenario before the update, got %T", ctx.OldEntity)
	}
	if err := h.refuseSharedTemplate(scenario); err != nil {
		return err
	}
	return models.UpdateScenarioTemplate(h.db, scenario, machine)
}

func (h *ScenarioMachineTemplateHook) requireReadableTemplate(ctx *hooks.HookContext, value any) error {
	templateID, ok := value.(uuid.UUID)
	if !ok {
		return entityErrors.NewValidationError("machine_template_id", fmt.Sprintf("%v is not a machine template id", value))
	}
	readable, err := CanReadMachineTemplate(h.db, ctx.UserID, ctx.UserRoles, templateID)
	if err != nil {
		return err
	}
	if !readable {
		return entityErrors.NewForbiddenError("This lab may only run on a machine template of its organization, or a public one")
	}
	return nil
}

// refuseSharedTemplate refuses a machine edit through the lab when the lab's
// template is public, frozen or run by another lab: their authors would get
// the change without the warning the template editor shows.
func (h *ScenarioMachineTemplateHook) refuseSharedTemplate(scenario *models.Scenario) error {
	if scenario.MachineTemplateID == nil {
		return nil // UpdateScenarioTemplate reports it
	}
	var template models.MachineTemplate
	if err := h.db.Select("id", "is_public", "frozen_at").First(&template, "id = ?", *scenario.MachineTemplateID).Error; err != nil {
		return err
	}
	var otherLabs int64
	if err := h.db.Model(&models.Scenario{}).
		Where("machine_template_id = ? AND id <> ?", template.ID, scenario.ID).Count(&otherLabs).Error; err != nil {
		return err
	}
	if template.IsPublic || template.FrozenAt != nil || otherLabs > 0 {
		return entityErrors.NewConflictError("This lab runs on a shared machine template: change the machine on the template, or copy it")
	}
	return nil
}
