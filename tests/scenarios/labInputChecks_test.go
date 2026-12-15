package scenarios_test

// Malformed or unknown inputs to a lab run's cable route and to the launch
// check: each answers its error before anything is asked of tt-backend.

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
)

// postPortBody posts body to the cable route of the learner's run.
func (f labRunFixture) postPortBody(t *testing.T, runID uuid.UUID, machine, port, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", f.learner); c.Set("userRoles", []string{"member"}); c.Next() })
	router.POST("/api/v1/scenario-sessions/:id/machines/:name/ports/:port", scenarioController.NewScenarioProgressController(f.db).SetLabPort)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scenario-sessions/"+runID.String()+"/machines/"+machine+"/ports/"+port, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestLabRun_SetPort_MalformedBodyOrUnknownMachine_RefusedBeforeTTBackend(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("allow_rewiring", true).Error)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	for name, body := range map[string]string{"no connected": `{}`, "not json": `connected`, "connected not a bool": `{"connected":"yes"}`} {
		w := f.postPortBody(t, run.ID, "router", "eth0", body)
		assert.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", name, w.Body.String())
	}
	assert.Equal(t, http.StatusNotFound, f.postPortBody(t, run.ID, "printer", "eth0", `{"connected":false}`).Code, "no such machine")
	assert.Empty(t, f.tt.nics, "nothing is asked of tt-backend")
}

// checkLab asks the launch check of the lab at path id, as the lab's author.
func (f launchCheckFixture) checkLab(t *testing.T, id string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", f.trainer); c.Set("userRoles", []string{"member"}); c.Next() })
	router.GET("/api/v1/scenarios/:id/launch-check", scenarioController.NewScenarioLaunchController(f.db).LaunchCheck)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenarios/"+id+"/launch-check?user_id="+f.learner, nil))
	return w
}

func TestLaunchCheck_BadOrUnknownLab(t *testing.T) {
	f := newLaunchCheckFixture(t)

	assert.Equal(t, http.StatusBadRequest, f.checkLab(t, "not-an-id").Code)
	w := f.checkLab(t, uuid.NewString())
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "Scenario not found")
}
