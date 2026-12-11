package scenarios_test

// What an author sets on a lab's drawing, beside the places: it is written,
// travels and reaches the learner as the author left it.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func TestLabDrawing_MachineColor_WrittenAndChecked(t *testing.T) {
	f := newCableFixture(t)
	create := map[string]any{"scenario_id": f.lab.ID, "name": "client", "machine_template_id": f.template.ID, "order": 2, "color": "green"}
	w := callTemplates(t, f.r, http.MethodPost, ems.ResourceBasePath("ScenarioMachine"), create)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	assert.Equal(t, "green", created["color"])
	url := ems.ResourceBasePath("ScenarioMachine") + "/" + created["id"].(string)
	stored := func() string {
		var machine models.ScenarioMachine
		require.NoError(t, f.db.First(&machine, "id = ?", created["id"]).Error)
		return machine.Color
	}

	require.Equal(t, http.StatusNoContent, callTemplates(t, f.r, http.MethodPatch, url, map[string]any{"color": "indigo"}).Code)
	assert.Equal(t, "indigo", stored())
	w = callTemplates(t, f.r, http.MethodPatch, url, map[string]any{"color": "#ff0000"})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"field":"color"`)
	assert.Equal(t, "indigo", stored())
	require.Equal(t, http.StatusNoContent, callTemplates(t, f.r, http.MethodPatch, url, map[string]any{"color": ""}).Code, "back to automatic")
	assert.Empty(t, stored())
}

// drawnLabInput is networkLabInput with its drawing set.
func drawnLabInput() dto.SeedScenarioInput {
	input := networkLabInput()
	input.Topology.Machines[0].Color, input.Topology.Machines[1].Color = "orange", "coral"
	return input
}

func TestLabDrawing_FilesAndCopies_CarryIt(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	seeder, want, org := services.NewScenarioSeedService(db), drawnLabInput().Topology, uuid.New()
	lab, _, err := seeder.SeedScenario(drawnLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)
	zipBytes, _, err := services.NewScenarioExportService(db).ExportAsArchive(lab.ID)
	require.NoError(t, err)
	imported, err := services.NewScenarioImporterService(db).ImportFromDirectory(extractArchiveForTest(t, zipBytes), "admin-1", administrator, &org, "upload")
	require.NoError(t, err)
	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(lab.ID, "admin-1", administrator, nil)
	require.NoError(t, err)

	for name, labID := range map[string]uuid.UUID{"json": lab.ID, "archive": imported.ID, "copy": copied.ID} {
		got := labNetwork(t, db, labID)
		colors := map[string]string{}
		for _, machine := range got.Machines {
			colors[machine.Name] = machine.Color
		}
		assert.Equal(t, map[string]string{"admin": want.Machines[0].Color, "router": want.Machines[1].Color, "client": ""}, colors, name)
	}

	plainInput := networkLabInput()
	plainInput.Title = "Not drawn"
	plainLab, _, err := seeder.SeedScenario(plainInput, "admin-1", administrator, nil)
	require.NoError(t, err)
	plain, err := json.Marshal(labNetwork(t, db, plainLab.ID))
	require.NoError(t, err)
	assert.NotContains(t, string(plain), "color", "a lab that sets none exports as before")
	wrong := drawnLabInput()
	wrong.Topology.Machines[1].Color = "pink"
	_, _, err = seeder.SeedScenario(wrong, "admin-1", administrator, nil)
	var contentErr *services.ScenarioContentError
	require.ErrorAs(t, err, &contentErr)
	assert.Contains(t, err.Error(), "pink")
}

// A lab of one machine keeps its colour in its file, on a platform without
// networks too.
func TestLabDrawing_LoneMachinesColor_Exported(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "lone", "author", nil, false)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: lab.ID, Title: "Look", StepType: "terminal"}).Error)
	require.NoError(t, db.Model(&models.ScenarioMachine{}).Where("scenario_id = ?", lab.ID).Update("color", "blue").Error)

	exported, err := services.NewScenarioExportService(db).ExportAsJSON(lab.ID)
	require.NoError(t, err)
	require.NotNil(t, exported.Topology)
	assert.Equal(t, "blue", exported.Topology.Machines[0].Color)

	exported.Title = "Lone again"
	again, _, err := services.NewScenarioSeedService(db).SeedScenario(*exported, "author", nil, nil)
	require.NoError(t, err)
	var main models.ScenarioMachine
	require.NoError(t, db.First(&main, "scenario_id = ?", again.ID).Error)
	assert.Equal(t, "blue", main.Color)
}

// runDrawing is the lab of the learner's run, as its page reads it.
func runDrawing(t *testing.T, f labRunFixture) (lab dto.RunLab) {
	t.Helper()
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	w := httptest.NewRecorder()
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &struct {
		Lab *dto.RunLab `json:"lab"`
	}{&lab}))
	return lab
}

func TestLabDrawing_TheRunShowsIt(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.ScenarioMachine{}).Where("scenario_id = ? AND name = ?", f.lab.ID, "router").Update("color", "coral").Error)

	for _, machine := range runDrawing(t, f).Machines {
		if machine.Name == "router" {
			assert.Equal(t, "coral", machine.Color)
		} else {
			assert.Empty(t, machine.Color)
		}
	}
}
