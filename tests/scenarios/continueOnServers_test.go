package scenarios_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// newBothRuntimesLab is the browser lab fixture set to run By account, on a
// plan that sends it to the browser: a lab that may run on either runtime.
func newBothRuntimesLab(t *testing.T) labRunFixture {
	t.Helper()
	f := newBrowserLabFixture(t)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineByAccount).Error)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("local_machines", paymentModels.LocalMachinesByAccountDefault).Error)
	return f
}

// continueOnServers asks, as userID, for run to go on on the servers.
func (f labRunFixture) continueOnServers(t *testing.T, userID string, run models.ScenarioSession) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	router.POST("/api/v1/scenario-sessions/:id/continue-on-servers", scenarioController.NewScenarioLaunchController(f.db).ContinueOnServers)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/scenario-sessions/"+run.ID.String()+"/continue-on-servers", nil))
	f.waitForTheBuild(t)
	return w
}

func (f labRunFixture) learnersRun(t *testing.T) models.ScenarioSession {
	t.Helper()
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	return run
}

// A browser run the learner's device cannot carry goes on on the servers, in
// the same attempt: a new lab run there, the steps already validated kept,
// the browser's machines ended, and its results still marked self-reported.
func TestContinueOnServers_BrowserRunMovesKeepingItsProgress(t *testing.T) {
	f := newBothRuntimesLab(t)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	browserRun := f.learnersRun(t)
	require.Equal(t, models.ScenarioMachineLocal, browserRun.Machine)
	now := time.Now()
	require.NoError(t, f.db.Create(&models.ScenarioStepProgress{SessionID: browserRun.ID, StepOrder: 0, Status: "completed", CompletedAt: &now}).Error)
	require.NoError(t, f.db.Model(&browserRun).Update("machine_reason", "quota").Error)

	w := f.continueOnServers(t, f.learner, browserRun)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	moved := f.learnersRun(t)
	assert.Equal(t, browserRun.ID, moved.ID, "the same attempt")
	assert.Equal(t, models.ScenarioMachineIncus, moved.Machine)
	assert.False(t, terminalModels.IsLocalSessionID(*moved.TerminalSessionID))
	assert.True(t, moved.SelfReported, "what was validated in the browser stays the learner's word")
	assert.Empty(t, moved.MachineReason, "the quota no longer says where it runs")
	require.Len(t, f.tt.labBodies, 1, "a lab run on the servers")
	var kept int64
	require.NoError(t, f.db.Model(&models.ScenarioStepProgress{}).Where("session_id = ? AND status = ?", moved.ID, "completed").Count(&kept).Error)
	assert.EqualValues(t, 1, kept)
	var liveInBrowser int64
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id LIKE ? AND state <> ?", terminalModels.LocalSessionIDPrefix+"%", terminalModels.StateDeleted).Count(&liveInBrowser).Error)
	assert.Zero(t, liveInBrowser, "every machine of the browser run ends")
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, models.ScenarioMachineIncus, body["machine"])
}

// Only the run's learner moves it; a lab that runs in the browser only stays
// there (the launch's refusal for a device that cannot run it), and a run
// already on the servers has nowhere to go.
func TestContinueOnServers_Refusals(t *testing.T) {
	t.Run("someone else's run", func(t *testing.T) {
		f := newBothRuntimesLab(t)
		require.Equal(t, http.StatusOK, f.launch(t).Code)

		w := f.continueOnServers(t, "someone-else", f.learnersRun(t))

		assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		assert.Equal(t, models.ScenarioMachineLocal, f.learnersRun(t).Machine)
	})

	t.Run("a lab for the browser only", func(t *testing.T) {
		f := newBrowserLabFixture(t)
		require.Equal(t, http.StatusOK, f.launch(t).Code)

		w := f.continueOnServers(t, f.learner, f.learnersRun(t))

		assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"reason":"local_machine_unavailable"`)
		assert.Empty(t, f.tt.labBodies)
	})

	t.Run("a run on the servers", func(t *testing.T) {
		f := newLabRunFixture(t, true)
		require.Equal(t, http.StatusOK, f.launch(t).Code)

		w := f.continueOnServers(t, f.learner, f.learnersRun(t))

		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"reason":"not_on_device"`)
	})
}

// A run that failed in the browser (its machine never came up, the build was
// reaped) is the case the move exists for: it goes on on the servers.
func TestContinueOnServers_ARunThatFailedInTheBrowserMoves(t *testing.T) {
	f := newBothRuntimesLab(t)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	require.NoError(t, f.db.Model(&models.ScenarioSession{}).Where("user_id = ?", f.learner).Update("status", "setup_failed").Error)

	w := f.continueOnServers(t, f.learner, f.learnersRun(t))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, models.ScenarioMachineIncus, f.learnersRun(t).Machine)
	assert.Equal(t, "active", f.learnersRun(t).Status)
}

// A move whose build fails on the servers puts the run back as it was, in
// the browser: its runtime always matches its terminal's.
func TestContinueOnServers_BuildFailsOnTheServers_TheRunStaysABrowserRun(t *testing.T) {
	f := newBothRuntimesLab(t)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	browserRun := f.learnersRun(t)
	require.NoError(t, f.db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", f.lab.ID).Update("background_script", "echo router-step").Error)
	f.tt.failScript = "router-step"

	f.continueOnServers(t, f.learner, browserRun)

	after := f.learnersRun(t)
	assert.Equal(t, *browserRun.TerminalSessionID, *after.TerminalSessionID)
	assert.Equal(t, models.ScenarioMachineLocal, after.Machine, "back on the terminal it came from, and on its runtime")
}

// With no room left on the servers for the learner's budget, the move is
// refused as a launch would be, and the browser run is left as it was.
func TestContinueOnServers_NoRoomOnTheServers_TheBrowserRunIsLeftAlone(t *testing.T) {
	f := newBothRuntimesLab(t)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	browserRun := f.learnersRun(t)
	f.tt.labRefusals = 1

	w := f.continueOnServers(t, f.learner, browserRun)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"reason":"budget_exhausted"`)
	after := f.learnersRun(t)
	assert.Equal(t, *browserRun.TerminalSessionID, *after.TerminalSessionID)
	assert.Equal(t, models.ScenarioMachineLocal, after.Machine)
	var browserRow terminalModels.Terminal
	require.NoError(t, f.db.First(&browserRow, "session_id = ?", *browserRun.TerminalSessionID).Error)
	assert.Equal(t, terminalModels.StateRunning, browserRow.State)
}

// canContinueOnServers is what the run info tells the page about the move.
func (f labRunFixture) canContinueOnServers(t *testing.T) any {
	t.Helper()
	w := httptest.NewRecorder()
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+f.learnersRun(t).ID.String()+"/info", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	return info["can_continue_on_servers"]
}

// The page offers "continue on the servers" only where the move works: a run
// on the learner's device of a lab that may run on a server.
func TestSessionInfo_SaysWhetherTheRunCanContinueOnServers(t *testing.T) {
	t.Run("a browser run of a lab for both", func(t *testing.T) {
		f := newBothRuntimesLab(t)
		require.Equal(t, http.StatusOK, f.launch(t).Code)
		assert.Equal(t, true, f.canContinueOnServers(t))
	})
	t.Run("a browser run of a lab for the browser only", func(t *testing.T) {
		f := newBrowserLabFixture(t)
		require.Equal(t, http.StatusOK, f.launch(t).Code)
		assert.Equal(t, false, f.canContinueOnServers(t))
	})
	t.Run("a run on the servers", func(t *testing.T) {
		f := newLabRunFixture(t, true)
		require.Equal(t, http.StatusOK, f.launch(t).Code)
		assert.Equal(t, false, f.canContinueOnServers(t))
	})
}

// A browser-only plan gives no server to go on on: the move is refused with
// the reason that offers another computer or a paid plan, and nothing is
// built on the servers.
func TestContinueOnServers_BrowserOnlyPlanIsRefused(t *testing.T) {
	f := newBothRuntimesLab(t)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("local_machines", paymentModels.LocalMachinesBrowserOnly).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	browserRun := f.learnersRun(t)
	require.Equal(t, models.ScenarioMachineLocal, browserRun.Machine)

	w := f.continueOnServers(t, f.learner, browserRun)

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "needs_paid_plan_or_device", body["reason"])
	assert.Empty(t, f.tt.labBodies, "nothing built on the servers")
	assert.Equal(t, models.ScenarioMachineLocal, f.learnersRun(t).Machine)
}
