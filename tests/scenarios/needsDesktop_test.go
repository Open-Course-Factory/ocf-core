package scenarios_test

// needs_desktop, a lab's word that it makes no sense without its desktop:
// read and written by the API and the files, and copied with the lab.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func desktopLabInput(needs *bool, display string) dto.SeedScenarioInput {
	return dto.SeedScenarioInput{Title: "Desktop lab", InstanceType: "s", MachineDisplay: &display, NeedsDesktop: needs,
		Steps: []dto.SeedStepInput{{Title: "Look"}}}
}

func needsDesktop(t *testing.T, db *gorm.DB, labID uuid.UUID) bool {
	t.Helper()
	var lab models.Scenario
	require.NoError(t, db.First(&lab, "id = ?", labID).Error)
	return lab.NeedsDesktop
}

func TestNeedsDesktop_FilesAndCopies_CarryIt(t *testing.T) {
	db := freshTestDB(t)
	seeder, org := services.NewScenarioSeedService(db), uuid.New()
	lab, _, err := seeder.SeedScenario(desktopLabInput(new(true), "desktop"), "author", nil, nil)
	require.NoError(t, err)
	require.True(t, needsDesktop(t, db, lab.ID))

	_, _, err = seeder.SeedScenario(desktopLabInput(nil, "desktop"), "author", nil, nil)
	require.NoError(t, err)
	assert.True(t, needsDesktop(t, db, lab.ID), "a file that does not say keeps it")

	exported, err := services.NewScenarioExportService(db).ExportAsJSON(lab.ID)
	require.NoError(t, err)
	assert.Equal(t, new(true), exported.NeedsDesktop)
	zipBytes, _, err := services.NewScenarioExportService(db).ExportAsArchive(lab.ID)
	require.NoError(t, err)
	imported, err := services.NewScenarioImporterService(db).ImportFromDirectory(extractArchiveForTest(t, zipBytes), "author", nil, &org, "upload")
	require.NoError(t, err)
	assert.True(t, needsDesktop(t, db, imported.ID), "through the archive")
	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(lab.ID, "author", nil, nil)
	require.NoError(t, err)
	assert.True(t, copied.NeedsDesktop, "a copy")

	_, _, err = seeder.SeedScenario(desktopLabInput(new(false), "desktop"), "author", nil, nil)
	require.NoError(t, err)
	assert.False(t, needsDesktop(t, db, lab.ID))
	exported, err = services.NewScenarioExportService(db).ExportAsJSON(lab.ID)
	require.NoError(t, err)
	raw, _ := json.Marshal(exported)
	assert.NotContains(t, string(raw), "needs_desktop", "a lab that does not need it exports as before")
}

func TestNeedsDesktop_API_WritesAndReadsIt(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "desktop-lab", "author", nil, false)
	assert.False(t, needsDesktop(t, db, lab.ID), "off until its author says so")
	r := setupScenarioPatchRouter(t, db, "author", []string{"administrator"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"needs_desktop": true, "machine_display": "desktop"})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var stored models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate").First(&stored, "id = ?", lab.ID).Error)
	output, err := scenarioRegistration.ScenarioToOutput(&stored)
	require.NoError(t, err)
	assert.True(t, output.NeedsDesktop)
	assert.True(t, scenarioRegistration.ScenarioFromCreateInput(dto.CreateScenarioInput{NeedsDesktop: true}).NeedsDesktop)
}
