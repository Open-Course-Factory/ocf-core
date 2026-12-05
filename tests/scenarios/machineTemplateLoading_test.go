package scenarios_test

// A scenario read without its machine template must never pass for a lab with
// an empty machine: an empty setup script, no features and the default
// display would start a broken run without a word.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func TestStartScenario_ScenarioWithoutItsTemplate_StartsNoRun(t *testing.T) {
	db := freshTestDB(t)
	scenario := models.Scenario{
		Name: "lost-template", Title: "Lost Template", CreatedByID: "creator-1",
		MachineTemplate: &models.MachineTemplate{InstanceType: "s", SetupScript: "echo build the world"},
	}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Step 1"}).Error)
	require.NoError(t, db.Exec("UPDATE scenarios SET machine_template_id = NULL WHERE id = ?", scenario.ID).Error)

	verifySvc := &bgTrackingVerificationService{}
	_, err := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc).
		StartScenario("learner-1", scenario.ID, "terminal-lost-template", "")

	require.ErrorIs(t, err, models.ErrMachineTemplateNotLoaded)
	var runs int64
	require.NoError(t, db.Model(&models.ScenarioSession{}).Where("scenario_id = ?", scenario.ID).Count(&runs).Error)
	assert.Zero(t, runs, "no run is recorded")
	assert.Empty(t, verifySvc.execCalls, "nothing runs in the container")
}

func TestScenarioToOutput_ScenarioLoadedWithoutItsTemplate_Fails(t *testing.T) {
	db := freshTestDB(t)
	scenario := models.Scenario{
		Name: "unloaded-template", Title: "Unloaded Template", CreatedByID: "creator-1",
		MachineTemplate: &models.MachineTemplate{InstanceType: "s", SetupScript: "echo build the world"},
	}
	require.NoError(t, db.Create(&scenario).Error)

	var loaded models.Scenario
	require.NoError(t, db.First(&loaded, "id = ?", scenario.ID).Error)
	_, err := scenarioRegistration.ScenarioToOutput(&loaded)

	require.ErrorIs(t, err, models.ErrMachineTemplateNotLoaded,
		"an editor shown an empty machine would save it back")
}
