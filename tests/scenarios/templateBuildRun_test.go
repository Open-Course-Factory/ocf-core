package scenarios_test

// A run copied from a template build already holds what the setup script
// made: the script never runs twice. Its steps still run, per run.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	ttServices "soli/formations/src/terminalTrainer/services"
)

func startLabOnTerminal(t *testing.T, db *gorm.DB, terminalSessionID, templateBuild string) *bgTrackingVerificationService {
	t.Helper()
	lab := models.Scenario{Name: "built-lab", Title: "Built lab", CreatedByID: "creator-1",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s", SetupScript: "echo template-setup"})}
	require.NoError(t, db.Create(&lab).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: lab.ID, Order: 0, Title: "Step 1", BackgroundScript: "echo step-setup"}).Error)
	require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: terminalSessionID, UserID: "student-1",
		State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Hour), TemplateBuild: templateBuild}).Error)

	verifySvc := &bgTrackingVerificationService{}
	session, err := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc).StartScenario("student-1", lab.ID, terminalSessionID, "")
	require.NoError(t, err)
	require.Equal(t, "active", waitForSetupDone(t, db, session.ID))
	return verifySvc
}

func scriptsRun(calls []execCall) string {
	var all []string
	for _, call := range calls {
		all = append(all, strings.Join(call.command, " "))
	}
	return strings.Join(all, "\n")
}

func TestRunFromATemplateBuild_SetupScriptNotRunAgain(t *testing.T) {
	db := freshTestDB(t)
	verifySvc := startLabOnTerminal(t, db, "built-terminal", "0123456789abcdef")

	assert.NotContains(t, scriptsRun(verifySvc.execCalls), "template-setup")
	assert.Contains(t, scriptsRun(verifySvc.execCalls), "step-setup")
}

func TestRunWithoutATemplateBuild_SetupScriptRuns(t *testing.T) {
	db := freshTestDB(t)
	verifySvc := startLabOnTerminal(t, db, "plain-terminal", "")

	assert.Contains(t, scriptsRun(verifySvc.execCalls), "template-setup")
}

// launchPrebuiltLab launches, through the real launch route, a lab whose
// template asks for builds, with its build on b1 in the given state.
func launchPrebuiltLab(t *testing.T, fake *fakeTemplateBuildTT, prebuild bool, buildStatus string) (*gorm.DB, models.MachineTemplate, int) {
	t.Helper()
	return launchPrebuiltLabWith(t, fake, buildStatus, func(lab *models.Scenario) { lab.MainTemplate().Prebuild = prebuild })
}

// launchPrebuiltLabWith is launchPrebuiltLab with a prebuilt template the
// caller edits before it is saved.
func launchPrebuiltLabWith(t *testing.T, fake *fakeTemplateBuildTT, buildStatus string, edit func(*models.Scenario)) (*gorm.DB, models.MachineTemplate, int) {
	t.Helper()
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	userID := "learner-" + uuid.NewString()
	seedPersistencePlan(t, db, userID, false)
	seedPersistenceUserKey(t, db, userID)
	lab := &models.Scenario{Name: "prebuilt-" + uuid.NewString(), Title: "Prebuilt", IsPublic: true, CreatedByID: userID,
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "S", OsType: "deb", Prebuild: true, SetupScript: "apt-get install -y nginx",
			CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "debian-12"}}})}
	edit(lab)
	require.NoError(t, db.Create(lab).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: lab.ID, Order: 0, Title: "Step 1", StepType: "terminal"}).Error)
	template := reloadTemplate(t, db, lab.MainMachine().MachineTemplateID)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", buildStatus, ""))

	w := launchScenarioForTest(t, setupPersistenceRouter(t, db, userID), lab.ID)
	return db, template, w.Code
}

func TestLaunch_ReadyTemplateBuild_ContainerCopiedFromIt(t *testing.T) {
	fake := newFakeTemplateBuildTT(t)
	db, template, code := launchPrebuiltLab(t, fake, true, models.TemplateBuildReady)
	require.Equal(t, http.StatusOK, code)

	sessions := fake.sessionBodies()
	require.Len(t, sessions, 1)
	assert.Equal(t, template.RecipeHash, sessions[0]["template_build"])
	var terminal terminalModels.Terminal
	require.NoError(t, db.Where("user_id LIKE ?", "learner-%").First(&terminal).Error)
	assert.Equal(t, template.RecipeHash, terminal.TemplateBuild, "the run skips the setup script")
}

// tt-backend lost the build: the run starts uncached, and the build is asked
// for again.
func TestLaunch_TemplateBuildMissingOnTheBackend_RunsUncachedAndRebuilds(t *testing.T) {
	fake := newFakeTemplateBuildTT(t)
	fake.missingBuild = true
	db, template, code := launchPrebuiltLab(t, fake, true, models.TemplateBuildReady)
	require.Equal(t, http.StatusOK, code)

	sessions := fake.sessionBodies()
	require.Len(t, sessions, 2)
	_, retriedWithBuild := sessions[1]["template_build"]
	assert.False(t, retriedWithBuild)
	var terminal terminalModels.Terminal
	require.NoError(t, db.Where("user_id LIKE ?", "learner-%").First(&terminal).Error)
	assert.Empty(t, terminal.TemplateBuild, "the run runs the setup script")
	require.Eventually(t, func() bool {
		builds := storedBuilds(db, template.RecipeHash)
		return len(builds) == 1 && builds[0].Status == models.TemplateBuildBuilding
	}, 5*time.Second, 20*time.Millisecond, "a rebuild is asked for, and its answer kept")
	require.Len(t, fake.requested(), 1)
	assert.Equal(t, template.RecipeHash, fake.requested()[0].Hash)
}

func TestLaunch_TemplateWithoutPrebuild_NoBuildUsed(t *testing.T) {
	fake := newFakeTemplateBuildTT(t)
	_, _, code := launchPrebuiltLab(t, fake, false, models.TemplateBuildReady)
	require.Equal(t, http.StatusOK, code)

	_, named := fake.sessionBodies()[0]["template_build"]
	assert.False(t, named)
}

func TestLaunch_BuildStillBuilding_NoBuildUsed(t *testing.T) {
	fake := newFakeTemplateBuildTT(t)
	_, _, code := launchPrebuiltLab(t, fake, true, models.TemplateBuildBuilding)
	require.Equal(t, http.StatusOK, code)

	_, named := fake.sessionBodies()[0]["template_build"]
	assert.False(t, named)
}

// A tt-backend that does not know template_build builds the machine from its
// distribution: the run must then run the setup script.
func TestLaunch_TerminalServerIgnoresTheBuild_SetupScriptRuns(t *testing.T) {
	fake := newFakeTemplateBuildTT(t)
	fake.ignoresTemplateBuild = true
	db, _, code := launchPrebuiltLab(t, fake, true, models.TemplateBuildReady)
	require.Equal(t, http.StatusOK, code)

	var terminal terminalModels.Terminal
	require.NoError(t, db.Where("user_id LIKE ?", "learner-%").First(&terminal).Error)
	assert.Empty(t, terminal.TemplateBuild, "only tt-backend's answer says the container was copied")
}

// A ready build is the saved recipe's own machine: a test boot copies it, runs
// no script, and shows what the script printed when the build ran it.
func TestTestBoot_ReadyBuild_CopiedAndItsOutputShown(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	require.NoError(t, db.Model(&template).Update("prebuild", true).Error)
	seedPersistenceUserKey(t, db, teacher)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildReady, ""))
	fake.status["b1/"+template.RecipeHash] = ttServices.TemplateBuildStatus{Hash: template.RecipeHash, Status: "ready", Output: "nginx installed"}

	w := testBoot(t, db, teacher, template.ID.String())
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var out struct {
		SetupOutput    string `json:"setup_output"`
		SetupExitCode  *int   `json:"setup_exit_code"`
		SetupFromBuild bool   `json:"setup_from_build"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.True(t, out.SetupFromBuild)
	assert.Nil(t, out.SetupExitCode, "no script ran")
	assert.Equal(t, "nginx installed", out.SetupOutput)
	assert.Equal(t, template.RecipeHash, fake.sessionBodies()[0]["template_build"])
	assert.Empty(t, fake.launch.execs)
	assert.Len(t, fake.launch.buildCompleted, 1, "the build window closes as after a script")
}
