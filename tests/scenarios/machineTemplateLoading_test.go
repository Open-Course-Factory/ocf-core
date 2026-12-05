package scenarios_test

// A scenario read without its machine template must never pass for a lab with
// an empty machine: an empty setup script, no features and the default
// display would start a broken run without a word.

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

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
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s", SetupScript: "echo build the world"}),
	}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Step 1"}).Error)
	dropTemplateOf(t, db, scenario.ID)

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
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s", SetupScript: "echo build the world"}),
	}
	require.NoError(t, db.Create(&scenario).Error)

	var loaded models.Scenario
	require.NoError(t, db.First(&loaded, "id = ?", scenario.ID).Error)
	_, err := scenarioRegistration.ScenarioToOutput(&loaded)

	require.ErrorIs(t, err, models.ErrMachineTemplateNotLoaded,
		"an editor shown an empty machine would save it back")
}

// dropTemplateOf leaves a lab without its main machine, so on no machine
// template, as a lab the migration missed would.
func dropTemplateOf(t *testing.T, db *gorm.DB, scenarioID uuid.UUID) {
	t.Helper()
	require.NoError(t, db.Exec("DELETE FROM scenario_machines WHERE scenario_id = ?", scenarioID).Error)
}

// One lab without its machine must not take the catalogue down with it: its
// card is dropped and logged, the others are listed.
func TestGetAvailableScenarios_LabWithoutItsTemplate_OthersStillListed(t *testing.T) {
	db := freshTestDB(t)
	broken := models.Scenario{Name: "broken-lab", Title: "Broken", IsPublic: true, Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"})}
	healthy := models.Scenario{Name: "healthy-lab", Title: "Healthy", IsPublic: true, Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"})}
	require.NoError(t, db.Create(&broken).Error)
	require.NoError(t, db.Create(&healthy).Error)
	dropTemplateOf(t, db, broken.ID)

	got := cards(t, db, "catalogue-reader")

	require.Len(t, got, 1)
	assert.Equal(t, healthy.ID.String(), got[0]["id"])
}

func TestGetSessionByTerminal_LabWithoutItsTemplate_Answers500(t *testing.T) {
	db := freshTestDB(t)
	scenario := models.Scenario{Name: "session-lost-template", Title: "Lost", CreatedByID: "creator-1",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"})}
	require.NoError(t, db.Create(&scenario).Error)
	terminalID := "terminal-" + uuid.NewString()
	require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: scenario.ID, UserID: "test-user-123",
		TerminalSessionID: &terminalID, Status: "active", StartedAt: time.Now()}).Error)
	dropTemplateOf(t, db, scenario.ID)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
	setupTestRouter(db).ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
}

func TestReadOnlySteps_LabWithoutItsTemplate_Answers500(t *testing.T) {
	db := freshTestDB(t)
	f := buildStepLibraryFixture(t, db)
	dropTemplateOf(t, db, f.public.ID)

	w := stepLibraryRequest(stepLibraryRouter(t, db, libTeacher), http.MethodGet, "/api/v1/scenarios/"+f.public.ID.String()+"/steps/read-only", nil)

	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "setup_script")
}

// Rebuilding a run in the learner's browser reads the lab's size from its
// machine: without it, nothing is built.
func TestResumeRebuild_LocalRunOfALabWithoutItsTemplate_Answers500(t *testing.T) {
	f := seedResumableRun(t, "resume-lost-template", resumeSeed{})
	require.NoError(t, f.db.Model(&f.run).Update("machine", models.ScenarioMachineLocal).Error)
	tt := newPreviewTTBackend(t)
	dropTemplateOf(t, f.db, f.scenario.ID)

	w := resumeRun(t, f)

	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Equal(t, 0, tt.createCalls())
}

// A lab owns its template one to one: deleting the lab retires the template
// with it, where the lab's own delete is undone too (soft delete).
func TestCleanUpDeletedScenario_SoftDeletesItsTemplate(t *testing.T) {
	db := freshTestDB(t)
	deleted := models.Scenario{Name: "deleted-lab", Title: "Deleted", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"})}
	kept := models.Scenario{Name: "kept-lab", Title: "Kept", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"})}
	require.NoError(t, db.Create(&deleted).Error)
	require.NoError(t, db.Create(&kept).Error)
	require.NoError(t, db.Delete(&deleted).Error)

	_, err := services.CleanUpDeletedScenario(db, deleted.ID)
	require.NoError(t, err)

	var live []models.MachineTemplate
	require.NoError(t, db.Find(&live).Error)
	require.Len(t, live, 1, "the deleted lab's template is gone, the other stays")
	assert.Equal(t, kept.MainMachine().MachineTemplateID, live[0].ID)
	var softDeleted int64
	require.NoError(t, db.Unscoped().Model(&models.MachineTemplate{}).Where("id = ?", deleted.MainMachine().MachineTemplateID).Count(&softDeleted).Error)
	assert.Equal(t, int64(1), softDeleted, "soft-deleted, not erased")
}

// A template another lab runs on, or a public one, is not the deleted lab's
// alone: it stays for the others.
func TestCleanUpDeletedScenario_KeepsATemplateOthersRunOn(t *testing.T) {
	db := freshTestDB(t)
	shared := models.MachineTemplate{InstanceType: "s", Name: "shared"}
	public := models.MachineTemplate{InstanceType: "s", Name: "public", IsPublic: true}
	require.NoError(t, db.Create(&shared).Error)
	require.NoError(t, db.Create(&public).Error)
	onShared := models.Scenario{Name: "deleted-on-shared", Title: "Deleted", Machines: []models.ScenarioMachine{{MachineTemplateID: shared.ID}}}
	otherOnShared := models.Scenario{Name: "kept-on-shared", Title: "Kept", Machines: []models.ScenarioMachine{{MachineTemplateID: shared.ID}}}
	onPublic := models.Scenario{Name: "deleted-on-public", Title: "Deleted", Machines: []models.ScenarioMachine{{MachineTemplateID: public.ID}}}
	for _, lab := range []*models.Scenario{&onShared, &otherOnShared, &onPublic} {
		require.NoError(t, db.Create(lab).Error)
	}

	for _, lab := range []*models.Scenario{&onShared, &onPublic} {
		require.NoError(t, db.Delete(lab).Error)
		_, err := services.CleanUpDeletedScenario(db, lab.ID)
		require.NoError(t, err)
	}

	var live int64
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id IN ?", []uuid.UUID{shared.ID, public.ID}).Count(&live).Error)
	assert.Equal(t, int64(2), live)
}
