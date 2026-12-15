package scenarios_test

// The ways a move to the servers is refused before or after its lab run is
// built: a run or lab that cannot be found, a run that is over, and a run
// another resume took or ended while the move built its machines.

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
)

func TestContinueOnServers_BadSessionID_BadRequest(t *testing.T) {
	f := newBothRuntimesLab(t)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", f.learner); c.Set("userRoles", []string{"member"}); c.Next() })
	router.POST("/api/v1/scenario-sessions/:id/continue-on-servers", scenarioController.NewScenarioLaunchController(f.db).ContinueOnServers)
	w := httptest.NewRecorder()

	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/scenario-sessions/not-an-id/continue-on-servers", nil))

	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// A run whose lab was deleted has no lab to build on the servers.
func TestContinueOnServers_LabGone_NotFoundAndNothingBuilt(t *testing.T) {
	f := newBothRuntimesLab(t)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	run := f.learnersRun(t)
	require.NoError(t, f.db.Delete(&models.Scenario{}, "id = ?", f.lab.ID).Error)

	w := f.continueOnServers(t, f.learner, run)

	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "Scenario not found")
	assert.Empty(t, f.tt.labBodies)
}

// A finished run is over: it does not go on anywhere.
func TestContinueOnServers_RunOver_Conflict(t *testing.T) {
	f := newBothRuntimesLab(t)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	require.NoError(t, f.db.Model(&models.ScenarioSession{}).Where("user_id = ?", f.learner).Update("status", "completed").Error)

	w := f.continueOnServers(t, f.learner, f.learnersRun(t))

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"reason":"run_over"`)
	assert.Empty(t, f.tt.labBodies)
}

// While the move builds its lab run, another resume takes the run (it is on
// another terminal now) or the run ends: the move is refused, the lab run it
// built is deleted, and the run is left as the other change made it.
func TestContinueOnServers_RunChangedWhileTheMoveBuilt_RefusedAndItsLabRunDeleted(t *testing.T) {
	for name, c := range map[string]struct {
		change map[string]any
		reason string
	}{
		"another resume took it": {map[string]any{"terminal_session_id": "terminal-of-the-other-resume"}, `"reason":"resume_in_progress"`},
		"it ended":               {map[string]any{"status": "completed"}, `"reason":"run_over"`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBothRuntimesLab(t)
			require.Equal(t, http.StatusOK, f.launch(t).Code)
			run := f.learnersRun(t)
			f.tt.mu.Lock()
			f.tt.onLab = func() {
				require.NoError(t, f.db.Model(&models.ScenarioSession{}).Where("id = ?", run.ID).Updates(c.change).Error)
			}
			f.tt.mu.Unlock()

			w := f.continueOnServers(t, f.learner, run)

			assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), c.reason)
			f.tt.mu.Lock()
			deleted := len(f.tt.deletedLabs) + len(f.tt.deletedSess)
			f.tt.mu.Unlock()
			assert.NotZero(t, deleted, "the lab run the refused move built is deleted")
			after := f.learnersRun(t)
			assert.Equal(t, models.ScenarioMachineLocal, after.Machine, "the move did not take the run")
		})
	}
}
