package scenarios_test

// A lab is a course lab or a challenge lab (Scenario.Kind): course by default,
// set on the generic routes and checked there.

import (
	"archive/zip"
	"bytes"
	"io"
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

func TestCreateScenario_KindDefaultsToCourse(t *testing.T) {
	db := freshTestDB(t)
	scenario := &models.Scenario{Name: "kind-default", Title: "Kind default", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "S"}), SourceType: "builtin", CreatedByID: "creator"}
	require.NoError(t, db.Create(scenario).Error)
	var stored models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate").First(&stored, "id = ?", scenario.ID).Error)
	assert.Equal(t, models.ScenarioKindCourse, stored.Kind)
	output, err := scenarioRegistration.ScenarioToOutput(&stored)
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioKindCourse, output.Kind)
}

func TestPATCHScenario_Kind_ChallengeStored_UnknownRefused(t *testing.T) {
	db := freshTestDB(t)
	scenario := &models.Scenario{Name: "kind", Title: "Kind", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "S"}), SourceType: "builtin", CreatedByID: "creator"}
	require.NoError(t, db.Create(scenario).Error)
	r := setupScenarioPatchRouter(t, db, "creator", []string{"administrator"})
	withScenarioHooks(t, db)
	url := "/scenarios/" + scenario.ID.String()
	storedKind := func() string {
		var s models.Scenario
		require.NoError(t, db.First(&s, "id = ?", scenario.ID).Error)
		return s.Kind
	}

	require.Equal(t, http.StatusNoContent, sendJSON(t, r, http.MethodPatch, url, map[string]any{"kind": models.ScenarioKindChallenge}).Code)
	assert.Equal(t, models.ScenarioKindChallenge, storedKind())
	for _, refused := range []string{"exam", ""} {
		w := sendJSON(t, r, http.MethodPatch, url, map[string]any{"kind": refused})
		assert.Equal(t, http.StatusBadRequest, w.Code, "%q: %s", refused, w.Body.String())
	}
	assert.Equal(t, models.ScenarioKindChallenge, storedKind(), "a refused kind changes nothing")
}

// A challenge's repository says so in its index.json; a lab that says nothing
// is a course lab, and a re-import that says nothing keeps the kind.
func TestImportScenario_KindFromIndex(t *testing.T) {
	db := freshTestDB(t)
	importer := services.NewScenarioImporterService(db)

	course, err := importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"flags": false`), "kind-user", nil, nil, "")
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioKindCourse, kindOf(t, db, course.ID))

	challenge, err := importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"kind": "challenge"`), "kind-user", nil, nil, "")
	require.NoError(t, err)
	require.Equal(t, course.ID, challenge.ID, "the same lab, imported again")
	assert.Equal(t, models.ScenarioKindChallenge, kindOf(t, db, challenge.ID))

	_, err = importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"flags": false`), "kind-user", nil, nil, "")
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioKindChallenge, kindOf(t, db, challenge.ID), "absent keeps")

	_, err = importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"kind": "exam"`), "kind-user", nil, nil, "")
	assert.Error(t, err, "an unknown kind is refused")
}

func kindOf(t *testing.T, db *gorm.DB, id uuid.UUID) string {
	t.Helper()
	var s models.Scenario
	require.NoError(t, db.First(&s, "id = ?", id).Error)
	return s.Kind
}

// An exported challenge lab re-imports as a challenge lab, from its archive
// and from its JSON export.
func TestExportImport_KeepsTheKind(t *testing.T) {
	db := freshTestDB(t)
	scenario := models.Scenario{
		Name: "kind-export", Title: "Kind Export", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"}), SourceType: "seed", CreatedByID: "user-1",
		Kind: models.ScenarioKindChallenge, Steps: []models.ScenarioStep{{Order: 0, Title: "Only Step", TextContent: "Content"}},
	}
	require.NoError(t, db.Create(&scenario).Error)
	exporter := services.NewScenarioExportService(db)

	archive, _, err := exporter.ExportAsArchive(scenario.ID)
	require.NoError(t, err)
	assert.Contains(t, string(indexJSONOf(t, archive)), `"kind": "challenge"`)

	exported, err := exporter.ExportAsJSON(scenario.ID)
	require.NoError(t, err)
	require.NotNil(t, exported.Kind)
	assert.Equal(t, models.ScenarioKindChallenge, *exported.Kind)
	exported.Title = "Kind Export Again"
	org := uuid.New()
	seeded, _, err := services.NewScenarioSeedService(db).SeedScenario(*exported, "user-1", nil, &org)
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioKindChallenge, kindOf(t, db, seeded.ID))
}

func indexJSONOf(t *testing.T, archive []byte) []byte {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	for _, f := range r.File {
		if f.Name == "index.json" {
			rc, err := f.Open()
			require.NoError(t, err)
			defer func() { _ = rc.Close() }()
			data, err := io.ReadAll(rc)
			require.NoError(t, err)
			return data
		}
	}
	t.Fatal("the archive has no index.json")
	return nil
}

func TestDuplicateScenario_KeepsTheKind(t *testing.T) {
	db := freshTestDB(t)
	source := createFullSourceScenario(t, db, nil)
	require.NoError(t, db.Model(&models.Scenario{}).Where("id = ?", source.ID).Update("kind", models.ScenarioKindChallenge).Error)

	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(source.ID, "user1", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, models.ScenarioKindChallenge, kindOf(t, db, copied.ID))
}
