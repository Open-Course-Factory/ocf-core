package scenarioHooks

import (
	"fmt"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScenarioStepMachineHook refuses a step naming a machine its lab does not
// have. Empty names the main machine, which every lab has.
type ScenarioStepMachineHook struct {
	db *gorm.DB
	hooks.BaseHook
}

func NewScenarioStepMachineHook(db *gorm.DB) hooks.Hook {
	return &ScenarioStepMachineHook{
		db: db,
		BaseHook: hooks.BaseHook{
			Name:       "scenario_step_machine",
			EntityName: "ScenarioStep",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
			Enabled:    true,
			Priority:   20, // after scenario_step_authorization
		},
	}
}

func (h *ScenarioStepMachineHook) Execute(ctx *hooks.HookContext) error {
	switch step := ctx.NewEntity.(type) {
	case *models.ScenarioStep:
		return h.requireLabMachine(step.ScenarioID, step.Machine)
	case map[string]any:
		machine, stated := step["machine"].(string)
		if !stated {
			return nil
		}
		old, ok := ctx.OldEntity.(*models.ScenarioStep)
		if !ok {
			return fmt.Errorf("scenario step machine: expected the step before the update, got %T", ctx.OldEntity)
		}
		return h.requireLabMachine(old.ScenarioID, machine)
	}
	return nil
}

func (h *ScenarioStepMachineHook) requireLabMachine(labID uuid.UUID, machine string) error {
	if machine == "" {
		return nil
	}
	var found int64
	if err := h.db.Model(&models.ScenarioMachine{}).Where("scenario_id = ? AND name = ?", labID, machine).Count(&found).Error; err != nil {
		return err
	}
	if found == 0 {
		return entityErrors.NewValidationError("machine", fmt.Sprintf("this lab has no machine %q", machine))
	}
	return nil
}
