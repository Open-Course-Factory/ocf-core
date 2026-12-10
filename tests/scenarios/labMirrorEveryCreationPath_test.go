package scenarios_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// A browser machine keeps the Debian mirror while its lab offers apps
// (MirrorOpen), and it reads them from its machines' templates. A
// creation path that left them anywhere else would close the mirror without a
// word, so every way a lab is made is checked here.
func TestMirrorOpen_LabOfferingApps_MadeByEveryCreationPath(t *testing.T) {
	db := freshTestDB(t)
	org := uuid.New()

	seedInput := fullyPopulatedScenarioInput()
	seedInput.MachineApps = []string{"nvim"}
	seeded, _, err := services.NewScenarioSeedService(db).SeedScenario(seedInput, "author", nil, &org)
	require.NoError(t, err)

	created := scenarioRegistration.ScenarioFromCreateInput(dto.CreateScenarioInput{
		Name: "created-with-apps", Title: "Created", InstanceType: "s",
		Machine: models.ScenarioMachineLocal, MachineApps: `["nvim"]`,
	})
	require.NoError(t, db.Create(created).Error)

	imported, err := services.NewScenarioImporterService(db).ImportFromDirectory(
		writeHostnameScenarioDir(t, `"machine": "local", "machine_apps": ["nvim"]`), "author", nil, nil, "")
	require.NoError(t, err)

	duplicated, err := services.NewScenarioDuplicateService(db).DuplicateScenario(seeded.ID, "author", nil, &org)
	require.NoError(t, err)

	learnerMachine := &terminalModels.Terminal{UserID: "learner-1"}
	for path, labID := range map[string]uuid.UUID{
		"create": created.ID, "seed": seeded.ID, "import": imported.ID, "duplicate": duplicated.ID,
	} {
		var lab models.Scenario
		require.NoError(t, db.Preload("Machines.MachineTemplate").First(&lab, "id = ?", labID).Error, path)
		assert.True(t, services.MirrorOpen(learnerMachine, lab), "%s: a lab offering apps keeps the mirror", path)
	}
}

// A desktop workstation installs the apps its launcher offers from the mirror,
// whichever machine of the lab it is: a run goes out through one tab.
func TestMirrorOpen_AnotherMachineOfTheLabOffersApps(t *testing.T) {
	main := models.ScenarioMachine{MachineTemplate: &models.MachineTemplate{}}
	desk := models.ScenarioMachine{Order: 1, MachineTemplate: &models.MachineTemplate{
		MachineDisplay: models.ScenarioMachineDisplayDesktop, MachineApps: `["htop"]`}}
	learnerMachine := &terminalModels.Terminal{UserID: "learner-1"}

	assert.True(t, services.MirrorOpen(learnerMachine, models.Scenario{Machines: []models.ScenarioMachine{main, desk}}))
	assert.False(t, services.MirrorOpen(learnerMachine, models.Scenario{Machines: []models.ScenarioMachine{main}}), "no machine offers apps")
	assert.False(t, services.MirrorOpen(learnerMachine, models.Scenario{}), "the run's lab is gone")
}
