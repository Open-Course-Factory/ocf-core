package scenarioHooks

import (
	"fmt"

	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// ScenarioMachineTemplateHook writes the machine fields of a scenario PATCH
// to the scenario's machine template, where they live, and takes them out of
// the scenario's own update. The API still edits a lab's machine through the
// lab.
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
	if len(machine) == 0 {
		return nil
	}
	scenario, ok := ctx.OldEntity.(*models.Scenario)
	if !ok {
		return fmt.Errorf("scenario machine update: expected the scenario before the update, got %T", ctx.OldEntity)
	}
	return models.UpdateScenarioTemplate(h.db, scenario, machine)
}
