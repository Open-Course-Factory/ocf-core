package scenarios_test

// A trainer prepares a lab's runs for their whole class ahead of the slot
// (/teacher/groups/:groupId/scenarios/:scenarioId/prepare): each learner's run
// is launched as their own launch would launch it, a few at a time per server.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	entityManagementModels "soli/formations/src/entityManagement/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
)

// classPrepareFixture is a launch check fixture: a class of an organization
// the lab is assigned to, its trainer, and one learner whose plan holds the
// lab; addLearner adds more.
type classPrepareFixture struct {
	launchCheckFixture
	router *gin.Engine
}

func newClassPrepareFixture(t *testing.T) classPrepareFixture {
	t.Helper()
	f := classPrepareFixture{launchCheckFixture: newLaunchCheckFixture(t)}
	gin.SetMode(gin.TestMode)
	f.router = gin.New()
	f.router.Use(func(c *gin.Context) {
		c.Set("userId", c.GetHeader("X-Test-User"))
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	ctrl := scenarioController.NewScenarioLaunchController(f.db)
	path := "/api/v1/teacher/groups/:groupId/scenarios/:scenarioId/"
	f.router.POST(path+"prepare", ctrl.PrepareClassLab)
	f.router.GET(path+"prepare", ctrl.ClassLabPreparation)
	f.router.DELETE(path+"prepare", ctrl.CancelClassLabPreparation)
	f.router.GET(path+"launch-check", ctrl.ClassLaunchCheck)
	t.Cleanup(func() { f.waitForTheQueue(t) })
	return f
}

// addLearner adds a learner to the class and its organization, with a plan
// of their own that holds the lab.
func (f classPrepareFixture) addLearner(t *testing.T) string {
	t.Helper()
	learner := "lab-learner-" + uuid.NewString()[:8]
	plan := &paymentModels.SubscriptionPlan{BaseModel: entityManagementModels.BaseModel{ID: uuid.New()}, Name: "Lab plan " + learner,
		Priority: 10, MaxSessionDurationMinutes: 60, MaxCPU: 8000, MaxMemoryMB: 8192, IsActive: true,
		BillingInterval: "month", Currency: "eur", NetworkAccessEnabled: true}
	require.NoError(t, f.db.Create(plan).Error)
	require.NoError(t, f.db.Create(&paymentModels.UserSubscription{UserID: learner, SubscriptionPlanID: plan.ID, Status: "active",
		SubscriptionType: "personal", CurrentPeriodStart: time.Now(), CurrentPeriodEnd: time.Now().AddDate(1, 0, 0)}).Error)
	seedPersistenceUserKey(t, f.db, learner)
	addOrgMember(t, f.db, f.orgID, learner, "member")
	addGroupMember(t, f.db, f.groupID, learner, "member")
	return learner
}

func (f classPrepareFixture) call(t *testing.T, method, endpoint, caller string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/teacher/groups/"+f.groupID.String()+"/scenarios/"+f.lab.ID.String()+"/"+endpoint, nil)
	req.Header.Set("X-Test-User", caller)
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}

// preparations reads the class's preparations as the trainer sees them.
func (f classPrepareFixture) preparations(t *testing.T) map[string]models.LabPreparation {
	t.Helper()
	code, body := f.call(t, http.MethodGet, "prepare", f.trainer)
	require.Equal(t, http.StatusOK, code, string(body))
	var items []models.LabPreparation
	require.NoError(t, json.Unmarshal(body, &items), string(body))
	byLearner := map[string]models.LabPreparation{}
	for _, item := range items {
		byLearner[item.UserID] = item
	}
	return byLearner
}

// waitForTheQueue waits until no preparation is open and no run is building,
// so no launch outlives the test.
func (f classPrepareFixture) waitForTheQueue(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		var open, building int64
		f.db.Model(&models.LabPreparation{}).Where("status IN ?", models.OpenLabPreparationStatuses).Count(&open)
		f.db.Model(&models.ScenarioSession{}).Where("status = ?", "provisioning").Count(&building)
		return open == 0 && building == 0
	}, 10*time.Second, 50*time.Millisecond, "the class's preparations settle")
}

func TestPrepareClassLab_EveryLearnerGetsTheirOwnRunReady(t *testing.T) {
	f := newClassPrepareFixture(t)
	second := f.addLearner(t)

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)

	require.Equal(t, http.StatusAccepted, code, string(body))
	f.waitForTheQueue(t)
	preparations := f.preparations(t)
	require.Len(t, preparations, 2)
	for _, learner := range []string{f.learner, second} {
		prepared := preparations[learner]
		assert.Equal(t, models.LabPreparationReady, prepared.Status, prepared)
		require.NotNil(t, prepared.ScenarioSessionID)
		var run models.ScenarioSession
		require.NoError(t, f.db.First(&run, "id = ?", *prepared.ScenarioSessionID).Error)
		assert.Equal(t, learner, run.UserID, "the run is the learner's own")
		assert.Equal(t, "active", run.Status)
		require.NotNil(t, run.TrainerID)
		assert.Equal(t, f.trainer, *run.TrainerID)
	}
	assert.Len(t, f.tt.labBodies, 2, "one lab run per learner")
}
