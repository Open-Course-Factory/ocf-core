package scenarios_test

// GET /scenarios/:id/launch-check?user_id= tells a trainer whether one of
// their learners can launch a lab, judged by the launch's own gate for that
// learner, and why not.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/payment/catalog"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
)

// launchCheckFixture is a lab run fixture whose lab belongs to an
// organization, written by a trainer who manages the class the learner is in.
type launchCheckFixture struct {
	labRunFixture
	trainer string
	orgID   uuid.UUID
	groupID uuid.UUID
}

func newLaunchCheckFixture(t *testing.T) launchCheckFixture {
	t.Helper()
	f := launchCheckFixture{labRunFixture: newLabRunFixture(t, true), trainer: "trainer-" + uuid.NewString()[:8]}
	f.orgID = createTestOrg(t, f.db, "org-owner")
	addOrgMember(t, f.db, f.orgID, f.trainer, "teacher")
	addOrgMember(t, f.db, f.orgID, f.learner, "member")
	f.groupID = createTestGroupInOrg(t, f.db, f.orgID, f.trainer)
	addGroupMember(t, f.db, f.groupID, f.learner, "member")
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).
		Updates(map[string]any{"organization_id": f.orgID, "created_by_id": f.trainer, "is_public": false}).Error)
	createScenarioAssignment(t, f.db, f.lab.ID, &f.groupID, nil, "group")
	return f
}

// check asks, as caller, whether learner can launch the lab.
func (f launchCheckFixture) check(t *testing.T, caller, learner string) (int, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", caller); c.Set("userRoles", []string{"member"}); c.Next() })
	router.GET("/api/v1/scenarios/:id/launch-check", scenarioController.NewScenarioLaunchController(f.db).LaunchCheck)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenarios/"+f.lab.ID.String()+"/launch-check?user_id="+learner, nil))
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return w.Code, body
}

func TestLaunchCheck_LearnerWhoseLabFits_CanLaunchNow(t *testing.T) {
	f := newLaunchCheckFixture(t)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, true, body["can_launch"], body)
	assert.Equal(t, true, body["fits_now"], body)
	size, _ := catalog.LookupSize("S")
	assert.Equal(t, map[string]any{"machines": float64(2), "cpu": float64(2 * size.CPU), "memory_mb": float64(2 * size.MemoryMB)}, body["needs"])
	plan := body["plan"].(map[string]any)
	assert.EqualValues(t, 8000, plan["max_cpu"])
	assert.EqualValues(t, 8192, plan["max_memory_mb"])
	assert.Equal(t, f.orgID.String(), body["organization_id"])
	assert.Empty(t, f.tt.labBodies, "a check builds nothing")
}

// A trainer probes only their own learners: someone outside their classes,
// or nobody at all, is refused alike.
func TestLaunchCheck_LearnerOutsideTheTrainersClasses_Refused(t *testing.T) {
	f := newLaunchCheckFixture(t)
	stranger := "stranger-" + uuid.NewString()[:8]
	otherClass := createTestGroupInOrg(t, f.db, f.orgID, "another-trainer")
	addGroupMember(t, f.db, otherClass, stranger, "member")

	for _, learner := range []string{stranger, "nobody-" + uuid.NewString()[:8]} {
		code, body := f.check(t, f.trainer, learner)

		assert.Equal(t, http.StatusForbidden, code, body)
		assert.NotContains(t, body, "can_launch")
	}
}
