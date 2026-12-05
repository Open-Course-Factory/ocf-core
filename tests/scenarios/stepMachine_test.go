package scenarios_test

// A step names the lab machine its scripts run on; empty is the main machine.

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/entityManagement/hooks"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func runStepMachineHook(t *testing.T, hookType hooks.HookType, newEntity, oldEntity any) error {
	t.Helper()
	return scenarioHooks.NewScenarioStepMachineHook(sharedTestDB).Execute(&hooks.HookContext{
		EntityName: "ScenarioStep", HookType: hookType, NewEntity: newEntity, OldEntity: oldEntity,
		UserID: "creator-1", UserRoles: []string{"member"},
	})
}

func TestStepMachine_MustNameAMachineOfTheLab(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "step-machine-lab", "creator-1", nil, false)
	other := makeScenario(t, db, "other-lab", "creator-1", nil, false)
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: other.ID, Name: "client", Order: 1,
		MachineTemplateID: other.MainMachine().MachineTemplateID}).Error)
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: lab.ID, Name: "server", Order: 1,
		MachineTemplateID: lab.MainMachine().MachineTemplateID}).Error)

	step := func(machine string) *models.ScenarioStep {
		return &models.ScenarioStep{ScenarioID: lab.ID, Title: "Step", Machine: machine}
	}
	assert.NoError(t, runStepMachineHook(t, hooks.BeforeCreate, step(""), nil), "empty is the main machine")
	assert.NoError(t, runStepMachineHook(t, hooks.BeforeCreate, step("server"), nil))
	assert.Error(t, runStepMachineHook(t, hooks.BeforeCreate, step("client"), nil), "a machine of another lab")

	stored := step("")
	assert.Error(t, runStepMachineHook(t, hooks.BeforeUpdate, map[string]any{"machine": "nowhere"}, stored))
	assert.NoError(t, runStepMachineHook(t, hooks.BeforeUpdate, map[string]any{"machine": "server"}, stored))
	assert.NoError(t, runStepMachineHook(t, hooks.BeforeUpdate, map[string]any{"title": "Renamed"}, stored))
}

// A step copied into a lab without its machine runs on that lab's main
// machine instead of naming one the lab does not have.
func TestCopySteps_MachineTheTargetLacks_RunsOnItsMainMachine(t *testing.T) {
	db := freshTestDB(t)
	source := makeScenario(t, db, "source-lab", "creator-1", nil, false)
	target := makeScenario(t, db, "target-lab", "creator-1", nil, false)
	for _, lab := range []*models.Scenario{source, target} {
		require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: lab.ID, Name: "client", Order: 1,
			MachineTemplateID: lab.MainMachine().MachineTemplateID}).Error)
	}
	require.NoError(t, db.Create(&models.ScenarioMachine{ScenarioID: source.ID, Name: "server", Order: 2,
		MachineTemplateID: source.MainMachine().MachineTemplateID}).Error)
	onServer := models.ScenarioStep{ScenarioID: source.ID, Title: "On server", Machine: "server"}
	onClient := models.ScenarioStep{ScenarioID: source.ID, Title: "On client", Order: 1, Machine: "client"}
	require.NoError(t, db.Create(&onServer).Error)
	require.NoError(t, db.Create(&onClient).Error)

	copies, err := services.NewScenarioDuplicateService(db).CopySteps(target.ID, []uuid.UUID{onServer.ID, onClient.ID}, nil)

	require.NoError(t, err)
	require.Len(t, copies, 2)
	assert.Equal(t, "", copies[0].Machine, "the target has no server")
	assert.Equal(t, "client", copies[1].Machine)
}
