package scenarioHooks

import (
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/models"
)

// ScenarioMachineHook refuses an unknown kind, machine or display, an app no
// scenario may offer on it, or a boot override a scenario may not set, on the
// generic create and edit routes; the import paths check the same rules
// (Scenario.SettingProblems) in ScenarioContentProblems.
type ScenarioMachineHook struct {
	hooks.BaseHook
}

func NewScenarioMachineHook() hooks.Hook {
	return &ScenarioMachineHook{
		BaseHook: hooks.BaseHook{
			Name:       "scenario_machine",
			EntityName: "Scenario",
			HookTypes:  []hooks.HookType{hooks.BeforeCreate, hooks.BeforeUpdate},
			Enabled:    true,
			Priority:   20, // after scenario_authorization
		},
	}
}

func (h *ScenarioMachineHook) Execute(ctx *hooks.HookContext) error {
	var scenario models.Scenario
	switch v := ctx.NewEntity.(type) {
	case *models.Scenario:
		scenario = *v
		if problem := models.NeedsDesktopProblem(v.NeedsDesktop, v.Machines); problem != "" {
			return entityErrors.NewValidationError("needs_desktop", problem)
		}
		// Before SettingProblems, which has only the sentence.
		if err := refuseLocalLabRun(v.Machine, models.LabNetwork{Machines: v.Machines, Switches: v.Switches, Cables: v.Cables}); err != nil {
			return err
		}
	case map[string]any:
		// DtoToMap dereferences the EditDto's pointers, so a patched value is
		// a string. An empty kind would be stored as is: the column default
		// only fills a create.
		if kind, set := v["kind"].(string); set && kind == "" {
			return entityErrors.NewValidationError("kind", "kind is empty")
		}
		scenario.Kind, _ = v["kind"].(string)
		scenario.Subject, _ = v["subject"].(string)
		scenario.Machine, _ = v["machine"].(string)
		machine := &models.MachineTemplate{}
		machine.MachineApps, _ = v["machine_apps"].(string)
		machine.MachineDisplay, _ = v["machine_display"].(string)
		machine.MachineBoot, _ = v["machine_boot"].(string)
		machine.ShellPrompt, _ = v["shell_prompt"].(string)
		scenario.Machines = models.MainMachineOn(machine)
	default:
		return nil
	}
	if problems := scenario.SettingProblems(); len(problems) > 0 {
		return entityErrors.NewValidationError(problems[0].Field, problems[0].Problem)
	}
	return nil
}
