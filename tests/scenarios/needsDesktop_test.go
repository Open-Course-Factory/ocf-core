package scenarios_test

// needs_desktop, a lab's word that it makes no sense without its desktop:
// read and written by the API and the files, copied with the lab, refused when
// no machine of the lab has one.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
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

// A file is judged on the whole lab it makes: its other machines and the
// templates it names included.
func TestNeedsDesktop_File_NeedsAMachineWithADesktop(t *testing.T) {
	db := freshTestDB(t)
	seeder := services.NewScenarioSeedService(db)
	_, _, err := seeder.SeedScenario(desktopLabInput(new(true), "terminal"), "admin-1", administrator, nil)
	var contentErr *services.ScenarioContentError
	require.ErrorAs(t, err, &contentErr)
	assert.Contains(t, err.Error(), "needs_desktop")
	assert.Zero(t, countLabRows(t, db, &models.Scenario{}))

	enableNetworkLabs(t, db)
	network := networkLabInput() // its "client" shows a desktop
	network.NeedsDesktop = new(true)
	_, _, err = seeder.SeedScenario(network, "admin-1", administrator, nil)
	require.NoError(t, err)

	desk := makeTemplate(t, db, "shared-desk", nil, true)
	require.NoError(t, db.Model(&desk).Update("machine_display", models.ScenarioMachineDisplayDesktop).Error)
	_, _, err = seeder.SeedScenario(dto.SeedScenarioInput{Title: "On a shared desk", NeedsDesktop: new(true), Steps: []dto.SeedStepInput{{Title: "Look"}},
		Topology: &dto.SeedTopologyInput{Machines: []dto.SeedLabMachineInput{{Name: "poste", Template: "shared-desk"}}}}, "admin-1", administrator, nil)
	require.NoError(t, err)
}

// needsDesktopRouter is the lab PATCH with every hook that guards it.
func needsDesktopRouter(t *testing.T, db *gorm.DB) (*gin.Engine, string, *models.Scenario) {
	t.Helper()
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})
	for _, hook := range scenarioHooks.NewLabTopologyHooks(db) {
		if hook.GetEntityName() != "Scenario" {
			continue
		}
		_ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName())
		require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(hook))
		t.Cleanup(func() { _ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName()) })
	}
	return r, "/scenarios/" + lab.ID.String(), lab
}

func TestNeedsDesktop_LabPatch_NeedsAMachineWithADesktop(t *testing.T) {
	db := freshTestDB(t)
	r, path, lab := needsDesktopRouter(t, db)
	patch := func(body map[string]any) int { return callTemplates(t, r, http.MethodPatch, path, body).Code }

	w := callTemplates(t, r, http.MethodPatch, path, map[string]any{"needs_desktop": true})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "desktop")
	assert.False(t, needsDesktop(t, db, lab.ID))

	assert.Equal(t, http.StatusNoContent, patch(map[string]any{"needs_desktop": true, "machine_display": "desktop"}), "both at once")
	assert.True(t, needsDesktop(t, db, lab.ID))
	assert.Equal(t, http.StatusBadRequest, patch(map[string]any{"machine_display": "terminal"}), "its only desktop")
	assert.Equal(t, http.StatusNoContent, patch(map[string]any{"title": "Another title"}))

	plain, desk := makeTemplate(t, db, "plain", nil, true), makeTemplate(t, db, "desk", nil, true)
	require.NoError(t, db.Model(&desk).Update("machine_display", models.ScenarioMachineDisplayDesktop).Error)
	assert.Equal(t, http.StatusBadRequest, patch(map[string]any{"machine_template_id": plain.ID}))
	assert.Equal(t, http.StatusNoContent, patch(map[string]any{"machine_template_id": desk.ID}))
	assert.Equal(t, http.StatusNoContent, patch(map[string]any{"needs_desktop": false, "machine_template_id": plain.ID}), "both at once")
}

func TestNeedsDesktop_NewLab_NeedsAMachineWithADesktop(t *testing.T) {
	create := func(display string) error {
		return scenarioHooks.NewScenarioMachineHook().Execute(&hooks.HookContext{EntityName: "Scenario", HookType: hooks.BeforeCreate,
			NewEntity: &models.Scenario{Title: "New", NeedsDesktop: true, Machines: models.MainMachineOn(&models.MachineTemplate{MachineDisplay: display})}})
	}

	assert.Error(t, create("terminal"))
	assert.NoError(t, create("desktop"))
}

// The lab's last desktop is neither removed nor moved to a template without
// one while the lab needs it.
func TestNeedsDesktop_TheLabsLastDesktopStays(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	plain := f.template
	f.template = makeTemplate(t, f.db, "desk", f.lab.OrganizationID, false)
	require.NoError(t, f.db.Model(&f.template).Update("machine_display", models.ScenarioMachineDisplayDesktop).Error)
	r := f.as(t, f.author)
	code, desk := f.addMachine(t, r, "desk", 1)
	require.Equal(t, http.StatusCreated, code, desk)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("needs_desktop", true).Error)
	machine := ems.ResourceBasePath("ScenarioMachine") + "/" + desk["id"].(string)

	assert.Equal(t, http.StatusConflict, callTemplates(t, r, http.MethodPatch, machine, map[string]any{"machine_template_id": plain.ID}).Code)
	assert.Equal(t, http.StatusConflict, callTemplates(t, r, http.MethodDelete, machine, nil).Code)
	assert.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, machine, map[string]any{"name": "bureau"}).Code)

	code, _ = f.addMachine(t, r, "desk2", 2)
	require.Equal(t, http.StatusCreated, code)
	assert.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, machine, nil).Code, "another one is left")
}
