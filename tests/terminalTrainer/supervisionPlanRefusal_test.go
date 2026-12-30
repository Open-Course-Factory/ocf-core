package terminalTrainer_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	terminalController "soli/formations/src/terminalTrainer/routes"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A supervision refused for the plan says so the way a launch refused for it
// does: a stable reason, and where the plan that refused comes from, so the
// front can tell the trainer which plan to change.
func TestSupervisionWall_PlanWithoutSupervision_RefusalCarriesReasonAndPlanSource(t *testing.T) {
	db := setupTestDB(t)
	group, _ := newSupervisedSession(t, db, "group-refused", "trainer-R", "learner-R")
	grantOrgSupervision(t, db, group, false)

	body := supervisionRefusalBody(t, db, "trainer-R", "GET", "/class-groups/:id/terminal-sessions",
		"/class-groups/"+group.ID.String()+"/terminal-sessions",
		terminalController.NewTerminalController(db).GetGroupTerminalSessions)

	assert.Equal(t, terminalController.ReasonSupervisionNotInPlan, body["reason"])
	assert.Equal(t, "organization", body["plan_source"])
	assert.Equal(t, "Your plan in this organization does not include terminal supervision", body["error_message"])
}

// Opening the supervision stream is refused in the same shape, before the
// socket is upgraded.
func TestSuperviseSession_PlanWithoutSupervision_RefusalCarriesReasonAndPlanSource(t *testing.T) {
	db := setupTestDB(t)
	group, sessionID := newSupervisedSession(t, db, "group-stream", "trainer-S", "learner-S")
	grantOrgSupervision(t, db, group, false)

	body := supervisionRefusalBody(t, db, "trainer-S", "GET", "/terminals/:id/supervise",
		"/terminals/"+sessionID+"/supervise",
		terminalController.NewTerminalController(db).SuperviseSession)

	assert.Equal(t, terminalController.ReasonSupervisionNotInPlan, body["reason"])
	assert.Equal(t, "organization", body["plan_source"])
}

// Taking the hand re-checks the plan and is refused with the plan that
// refused, as the wall and the stream answer it.
func TestSupervision_TakeHand_PlanWithoutSupervision_RefusalNamesThePlan(t *testing.T) {
	db := setupTestDB(t)
	group, sessionID := newSupervisedSession(t, db, "group-hand", "trainer-H", "learner-H")
	grantOrgSupervision(t, db, group, false)

	err := terminalController.TakeHandForSupervision(db, &mockSupervisionAudit{}, "trainer-H", false, sessionID, group.ID.String())

	var refusal *terminalController.SupervisionRefusal
	require.ErrorAs(t, err, &refusal)
	require.NotNil(t, refusal.Plan)
	assert.Equal(t, "organization", string(refusal.Plan.Source))
}

// supervisionRefusalBody serves one request as callerID and decodes the 403 it
// must answer.
func supervisionRefusalBody(t *testing.T, db *gorm.DB, callerID, method, route, path string, handler gin.HandlerFunc) map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", callerID)
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	router.Handle(method, route, handler)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(method, path, nil))

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body
}
