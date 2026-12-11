package scenarios_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// launchedRun launches the lab and gives its run, its build settled.
func (f labRunFixture) launchedRun(t *testing.T) models.ScenarioSession {
	t.Helper()
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	return run
}

// preparation is the run's preparation as its page reads it.
func (f labRunFixture) preparation(t *testing.T, run models.ScenarioSession) *dto.RunPreparation {
	t.Helper()
	w := httptest.NewRecorder()
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Preparation *dto.RunPreparation `json:"preparation"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	return info.Preparation
}

func stillProvisioning(t *testing.T, db *gorm.DB, run models.ScenarioSession) {
	t.Helper()
	require.NoError(t, db.Model(&run).Update("status", "provisioning").Error)
}

// stillBuilding puts a launched run back in its launch.
func stillBuilding(t *testing.T, db *gorm.DB, run models.ScenarioSession) {
	t.Helper()
	require.NoError(t, db.Model(&run).Updates(map[string]any{"status": "provisioning", "build_seconds": nil}).Error)
}

func buildStates(preparation *dto.RunPreparation) map[string]string {
	states := map[string]string{}
	for _, machine := range preparation.Machines {
		states[machine.Name] = machine.State
	}
	return states
}

func TestRunPreparation_LabRun_EachMachineWithItsState(t *testing.T) {
	f := newLabRunFixture(t, true)
	run := f.launchedRun(t)
	stillBuilding(t, f.db, run)
	main := f.lab.MainMachine().Name
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("lab_machine = ?", "router").
		Update("build_state", terminalModels.BuildStateSetup).Error)

	preparation := f.preparation(t, run)

	require.NotNil(t, preparation)
	assert.Equal(t, map[string]string{main: "ready", "router": "setup"}, buildStates(preparation))
	assert.Equal(t, main, preparation.Machines[0].Name, "the main machine first")
}

func TestRunPreparation_BuiltRun_NoneIsSent(t *testing.T) {
	f := newLabRunFixture(t, true)

	assert.Nil(t, f.preparation(t, f.launchedRun(t)))
}

func TestRunPreparation_MachineCopiedFromItsTemplateBuild_Copied(t *testing.T) {
	f := newLabRunFixture(t, true)
	prebuildLabMachines(t, f, "main")
	run := f.launchedRun(t)
	stillBuilding(t, f.db, run)

	assert.Equal(t, "copied", buildStates(f.preparation(t, run))[f.lab.MainMachine().Name])
}

func TestRunPreparation_SetupFails_NamesTheMachine(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.tt.failScript = "router-setup"
	run := f.launchedRun(t)
	require.Equal(t, "setup_failed", run.Status)

	preparation := f.preparation(t, run)

	require.NotNil(t, preparation, "the page says which machine failed")
	assert.Equal(t, "failed", buildStates(preparation)["router"])
}

func TestRunPreparation_UsualTime_MedianOfTheLabsRecentBuilds(t *testing.T) {
	f := newLabRunFixture(t, true)
	run := f.launchedRun(t)
	require.NotNil(t, run.BuildSeconds, "a finished build records its time")
	stillBuilding(t, f.db, run)
	assert.Nil(t, f.preparation(t, run).UsualSeconds, "no history")

	for _, seconds := range []int{20, 300, 40} {
		require.NoError(t, f.db.Create(&models.ScenarioSession{ScenarioID: f.lab.ID, UserID: "other", Machine: run.Machine,
			Status: "completed", StartedAt: run.StartedAt, BuildSeconds: &seconds}).Error)
	}
	require.NoError(t, f.db.Create(&models.ScenarioSession{ScenarioID: f.lab.ID, UserID: "other", Machine: "elsewhere",
		Status: "completed", StartedAt: run.StartedAt, BuildSeconds: new(9000)}).Error)

	assert.Equal(t, new(40), f.preparation(t, run).UsualSeconds, "the median, on the run's own runtime")
}

// Moving on to a step whose script runs in the background is provisioning too,
// but the lab is built: the step says it is being prepared, not the lab.
func TestRunPreparation_LaterStepBeingPrepared_NoneIsSent(t *testing.T) {
	f := newLabRunFixture(t, true)
	run := f.launchedRun(t)
	stillProvisioning(t, f.db, run)

	assert.Nil(t, f.preparation(t, run))
}

// On a server the machines are created before the launch is answered: that is
// most of the wait, so it counts.
func TestRunPreparation_BuildTime_CountsFromTheMachinesCreation(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.tt.onExec = func(string) {
		f.db.Model(&terminalModels.Terminal{}).Where("user_id = ?", f.learner).
			UpdateColumn("created_at", time.Now().Add(-25*time.Second))
	}

	run := f.launchedRun(t)

	require.NotNil(t, run.BuildSeconds)
	assert.GreaterOrEqual(t, *run.BuildSeconds, 25)
}

// The card says what a launch will prepare, so the page can show it while
// the launch is still being answered.
func TestAvailableScenarios_LabCard_SaysWhatALaunchPrepares(t *testing.T) {
	f := newLabRunFixture(t, true)
	card := f.labCard(t)
	require.Equal(t, "incus", card["machine"])
	for _, seconds := range []int{20, 300, 40} {
		require.NoError(t, f.db.Create(&models.ScenarioSession{ScenarioID: f.lab.ID, UserID: "other", Machine: "incus",
			Status: "completed", StartedAt: time.Now(), BuildSeconds: &seconds}).Error)
	}

	require.NoError(t, f.db.Model(&models.ScenarioMachine{}).Where("scenario_id = ? AND name = ?", f.lab.ID, "router").Update("color", "coral").Error)

	assert.NotContains(t, card["preparation"], "usual_seconds", "no history yet")
	assert.Equal(t, map[string]any{
		"usual_seconds": float64(40),
		"machines":      []any{map[string]any{"name": f.lab.MainMachine().Name}, map[string]any{"name": "router", "order": float64(1), "color": "coral"}},
		"switches":      []any{"lan"},
	}, f.labCard(t)["preparation"])
}

// Alone, the machine goes by its hostname, as on the run's page.
func TestLaunchPreparations_LoneMachine_NamedAfterItsHostname(t *testing.T) {
	lab := models.Scenario{Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "S", Hostname: "web"})}

	preparationOf, err := services.LaunchPreparations(freshTestDB(t), services.MachineSwitches{}, []models.Scenario{lab})

	require.NoError(t, err)
	assert.Equal(t, []dto.PreparedMachine{{Name: "web"}}, preparationOf(lab, "incus").Machines)
}

// A desktop shows as one only where the run will show it: in the browser, its
// switch on, for one machine of the lab.
func TestLaunchPreparations_Desktop_OnlyWhereTheRunShowsOne(t *testing.T) {
	lab := labWithDesktops(1)
	lab.Machines[0].MachineTemplate.MachineDisplay = models.ScenarioMachineDisplayDesktop
	shown := func(desktopOn bool, runtime string) []bool {
		preparationOf, err := services.LaunchPreparations(freshTestDB(t), services.MachineSwitches{Local: true, Desktop: desktopOn}, []models.Scenario{lab})
		require.NoError(t, err)
		machines := preparationOf(lab, runtime).Machines
		return []bool{machines[0].Desktop, machines[1].Desktop}
	}

	assert.Equal(t, []bool{true, false}, shown(true, models.ScenarioMachineLocal))
	assert.Equal(t, []bool{false, false}, shown(false, models.ScenarioMachineLocal))
	assert.Equal(t, []bool{false, false}, shown(true, models.ScenarioMachineIncus))
}
