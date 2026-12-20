package scenarios_test

// A lab says what it teaches (Scenario.Subject), one of a fixed list or none:
// the catalogue colours a lab by it.

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func subjectOf(t *testing.T, db *gorm.DB, id uuid.UUID) string {
	t.Helper()
	var s models.Scenario
	require.NoError(t, db.First(&s, "id = ?", id).Error)
	return s.Subject
}

func TestPATCHScenario_Subject_OneOfTheListStored_UnknownRefused(t *testing.T) {
	db := freshTestDB(t)
	scenario := &models.Scenario{Name: "subject", Title: "Subject", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "S"}), SourceType: "builtin", CreatedByID: "creator"}
	require.NoError(t, db.Create(scenario).Error)
	r := setupScenarioPatchRouter(t, db, "creator", []string{"administrator"})
	withScenarioHooks(t, db)
	url := "/scenarios/" + scenario.ID.String()

	require.Equal(t, http.StatusNoContent, sendJSON(t, r, http.MethodPatch, url, map[string]any{"subject": models.ScenarioSubjectNetwork}).Code)
	assert.Equal(t, models.ScenarioSubjectNetwork, subjectOf(t, db, scenario.ID))
	var stored models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate").First(&stored, "id = ?", scenario.ID).Error)
	output, err := scenarioRegistration.ScenarioToOutput(&stored)
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioSubjectNetwork, output.Subject)

	w := sendJSON(t, r, http.MethodPatch, url, map[string]any{"subject": "cooking"})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "linux, sysadmin, network, containers, programming, security", "the refusal names the list")
	assert.Equal(t, models.ScenarioSubjectNetwork, subjectOf(t, db, scenario.ID), "a refused subject changes nothing")

	require.Equal(t, http.StatusNoContent, sendJSON(t, r, http.MethodPatch, url, map[string]any{"subject": ""}).Code)
	assert.Equal(t, "", subjectOf(t, db, scenario.ID), "no subject is allowed")
}

// The catalogue card says what the lab teaches, so the page colours it.
func TestGetAvailableScenarios_CardCarriesTheSubject(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, false, "", models.ScenarioMachineIncus)
	require.NoError(t, db.Model(scenario).Update("subject", models.ScenarioSubjectContainers).Error)

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, models.ScenarioSubjectContainers, got[0]["subject"])
}

// A lab's repository says what it teaches in its index.json
// (extensions.ocf.subject); a re-import that says nothing keeps it.
func TestImportScenario_SubjectFromIndex(t *testing.T) {
	db := freshTestDB(t)
	importer := services.NewScenarioImporterService(db)

	lab, err := importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"subject": "security"`), "subject-user", nil, nil, "")
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioSubjectSecurity, subjectOf(t, db, lab.ID))

	_, err = importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"flags": false`), "subject-user", nil, nil, "")
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioSubjectSecurity, subjectOf(t, db, lab.ID), "absent keeps")

	_, err = importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"subject": "cooking"`), "subject-user", nil, nil, "")
	assert.Error(t, err, "an unknown subject is refused")
}

// An exported lab keeps its subject, from its archive and from its JSON
// export.
func TestExportImport_KeepsTheSubject(t *testing.T) {
	db := freshTestDB(t)
	scenario := models.Scenario{
		Name: "subject-export", Title: "Subject Export", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"}), SourceType: "seed", CreatedByID: "user-1",
		Subject: models.ScenarioSubjectNetwork, Steps: []models.ScenarioStep{{Order: 0, Title: "Only Step", TextContent: "Content"}},
	}
	require.NoError(t, db.Create(&scenario).Error)
	exporter := services.NewScenarioExportService(db)

	archive, _, err := exporter.ExportAsArchive(scenario.ID)
	require.NoError(t, err)
	assert.Contains(t, string(indexJSONOf(t, archive)), `"subject": "network"`)

	exported, err := exporter.ExportAsJSON(scenario.ID)
	require.NoError(t, err)
	require.NotNil(t, exported.Subject)
	assert.Equal(t, models.ScenarioSubjectNetwork, *exported.Subject)
	exported.Title = "Subject Export Again"
	org := uuid.New()
	seeded, _, err := services.NewScenarioSeedService(db).SeedScenario(*exported, "user-1", nil, &org)
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioSubjectNetwork, subjectOf(t, db, seeded.ID))
}

func TestDuplicateScenario_KeepsTheSubject(t *testing.T) {
	db := freshTestDB(t)
	source := createFullSourceScenario(t, db, nil)
	require.NoError(t, db.Model(&models.Scenario{}).Where("id = ?", source.ID).Update("subject", models.ScenarioSubjectProgramming).Error)

	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(source.ID, "user1", nil, nil)

	require.NoError(t, err)
	assert.Equal(t, models.ScenarioSubjectProgramming, subjectOf(t, db, copied.ID))
}
