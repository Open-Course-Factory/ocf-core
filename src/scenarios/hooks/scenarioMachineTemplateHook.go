package scenarioHooks

import (
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// ScenarioMachineTemplateHook writes the machine fields of a scenario PATCH
// to the scenario's machine template, where they live, and takes them out of
// the scenario's own update. The API still edits a lab's machine through the
// lab.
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
			Priority:   30, // after scenario_authorization and scenario_machine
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
	var scenario models.Scenario
	if err := h.db.Select("id", "machine_template_id").First(&scenario, "id = ?", ctx.EntityID).Error; err != nil {
		return err
	}
	return models.UpdateScenarioTemplate(h.db, &scenario, machine)
}
