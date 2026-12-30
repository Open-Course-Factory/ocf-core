package scenarios_test

// The internet switch of a lab run: plugged only when the learner's plan
// grants the network and no trainer cut it, whichever way the cut reaches the
// run (a class of this lab, or the organization the run is launched in).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	auditModels "soli/formations/src/audit/models"
	orgModels "soli/formations/src/organizations/models"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
	testTools "soli/formations/tests/testTools"
)

func (f labRunFixture) launchIn(t *testing.T, orgID string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", f.learner)
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	ctrl := scenarioController.NewScenarioLaunchController(f.db)
	router.POST("/api/v1/scenario-sessions/launch", paymentMiddleware.InjectOrgContext(),
		paymentMiddleware.InjectEffectivePlan(paymentServices.NewEffectivePlanService(f.db)), paymentMiddleware.RequirePlan(), ctrl.LaunchScenario)
	body, _ := json.Marshal(map[string]string{"scenario_id": f.lab.ID.String()})
	target := "/api/v1/scenario-sessions/launch"
	if orgID != "" {
		target += "?organization_id=" + orgID
	}
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	f.waitForTheBuild(t)
	return w
}

// cableRouterToInternet puts the lab's router on an internet switch.
func (f labRunFixture) cableRouterToInternet(t *testing.T) {
	t.Helper()
	inet := models.ScenarioSwitch{ScenarioID: f.lab.ID, Name: "internet", Kind: models.SwitchKindInternet}
	require.NoError(t, f.db.Create(&inet).Error)
	var router models.ScenarioMachine
	require.NoError(t, f.db.First(&router, "scenario_id = ? AND name = ?", f.lab.ID, "router").Error)
	require.NoError(t, f.db.Create(&models.ScenarioCable{ScenarioID: f.lab.ID, MachineID: router.ID, Port: "wan", SwitchID: inet.ID}).Error)
}

// routerRequest is the router's machine in the lab run tt-backend was asked for.
func (f labRunFixture) routerRequest(t *testing.T) map[string]any {
	t.Helper()
	require.Len(t, f.tt.labBodies, 1)
	return f.tt.labBodies[0]["machines"].([]any)[1].(map[string]any)
}

func TestLabRunInternet_PlanWithNetwork_PlugsTheInternetPort(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.cableRouterToInternet(t)

	require.Equal(t, http.StatusOK, f.launchIn(t, "").Code)

	router := f.routerRequest(t)
	assert.Contains(t, fmt.Sprint(router["nics"]), "internet")
	assert.Equal(t, map[string]any{"network": true}, router["features"], "the internet port needs the network feature")
	assert.Contains(t, fmt.Sprint(f.tt.labBodies[0]["switches"]), "internet")
}

func TestLabRunInternet_PlanWithoutNetwork_NoInternetSwitch(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.cableRouterToInternet(t)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("network_access_enabled", false).Error)

	require.Equal(t, http.StatusOK, f.launchIn(t, "").Code)

	assert.NotContains(t, fmt.Sprint(f.routerRequest(t)["nics"]), "internet")
	assert.NotContains(t, fmt.Sprint(f.tt.labBodies[0]["switches"]), "internet")
}

func TestLabRunInternet_CutInTheLaunchOrganization_NoInternetPort(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.cableRouterToInternet(t)
	launchOrg := createTestOrg(t, f.db, "cut-owner")
	addOrgMember(t, f.db, launchOrg, f.learner, orgModels.OrgRoleMember)
	cutClass := assignToNewClass(t, f.db, f.learner, privateScenario(t, f.db, "cut-holder", &launchOrg).ID, &launchOrg)
	seatOnTheClass(t, f.db, cutClass, f.learner)
	require.NoError(t, testTools.SeedNetworkCut(f.db, f.learner, cutClass, &launchOrg, "cut-manager"))

	w := f.launchIn(t, launchOrg.String())

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	router := f.routerRequest(t)
	assert.Equal(t, true, router["network_disabled"])
	assert.NotContains(t, fmt.Sprint(router["nics"]), "internet", "a cut learner gets no internet port")
}

func TestLabRunInternet_CutInAClassOfThisLab_NoInternetPort(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.cableRouterToInternet(t)
	class := assignToNewClass(t, f.db, f.learner, f.lab.ID, nil)
	require.NoError(t, testTools.SeedNetworkCut(f.db, f.learner, class, nil, "cut-manager"))

	w := f.launchIn(t, "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, fmt.Sprint(f.routerRequest(t)["nics"]), "internet")
}

// In a lab that lets learners rewire, the internet cable is cut and plugged
// back like any other.
func TestLabRunInternet_LearnerCutsTheInternetCable_AndPlugsItBack(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.cableRouterToInternet(t)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("allow_rewiring", true).Error)
	require.Equal(t, http.StatusOK, f.launchIn(t, "").Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	w := f.setPort(t, run.ID, f.learner, "router", "wan", false)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.False(t, f.labCables(t, run.ID)["router/wan"])

	w = f.setPort(t, run.ID, f.learner, "router", "wan", true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.True(t, f.labCables(t, run.ID)["router/wan"])
}

// The learner's cable never gives back the internet a trainer cut.
func TestLabRunInternet_LearnerPlugsBackWhatTheTrainerCut_Forbidden(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.cableRouterToInternet(t)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("allow_rewiring", true).Error)
	require.Equal(t, http.StatusOK, f.launchIn(t, "").Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("lab_machine = ?", "router").Update("network_disabled", true).Error)

	w := f.setPort(t, run.ID, f.learner, "router", "wan", true)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"reason":"internet_cut"`)
	assert.Empty(t, f.tt.nics, "tt-backend is never asked")
}

// A trainer's cut named on one machine of a lab run reaches every machine of
// the run: tt-backend unplugs each one's internet port.
func TestLabRunInternet_TrainerCutOnOneMachine_ReachesEveryMachine(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.AutoMigrate(&auditModels.AuditLog{}), "a trainer's cut is audited")
	f.cableRouterToInternet(t)
	require.Equal(t, http.StatusOK, f.launchIn(t, "").Code)
	machines := f.labTerminals(t)

	results, err := terminalServices.NewParticipantControlsService(f.db).SetNetwork(
		terminalServices.ControlActor{UserID: "trainer", IsAdmin: true}, f.learner, terminalServices.GlobalControlScope(),
		false, []string{machines["main"].SessionID})

	require.NoError(t, err)
	assert.Contains(t, f.tt.otherCalls, "POST /1.0/admin/sessions/"+machines["router"].SessionID+"/network")
	var router terminalModels.Terminal
	require.NoError(t, f.db.First(&router, "session_id = ?", machines["router"].SessionID).Error)
	assert.True(t, router.NetworkDisabled, "the router's cut is recorded")
	assert.Len(t, results, 2, "one result per machine")
}

// The internet cable is drawn as the trainer left it: unplugged while cut.
func TestLabRunInternet_Info_DrawsTheCutInternetCableUnplugged(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.AutoMigrate(&auditModels.AuditLog{}), "a trainer's cut is audited")
	f.cableRouterToInternet(t)
	require.Equal(t, http.StatusOK, f.launchIn(t, "").Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	require.True(t, f.labCables(t, run.ID)["router/wan"])

	_, err := terminalServices.NewParticipantControlsService(f.db).SetNetwork(
		terminalServices.ControlActor{UserID: "trainer", IsAdmin: true}, f.learner, terminalServices.GlobalControlScope(), false, nil)
	require.NoError(t, err)

	assert.False(t, f.labCables(t, run.ID)["router/wan"])
}

// A plan without network access starts the run without its internet port: the
// cable is drawn unplugged, not as one that works.
func TestLabRunInternet_Info_PlanWithoutNetwork_DrawsTheInternetCableUnplugged(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.cableRouterToInternet(t)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("network_access_enabled", false).Error)
	require.Equal(t, http.StatusOK, f.launchIn(t, "").Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	plugged, told := f.labCables(t, run.ID)["router/wan"]

	assert.True(t, told, "the run says the cable's state")
	assert.False(t, plugged)
}

// While its machines are being created, tt-backend reports no port: an
// internet cable the plan grants is then left without a state, never cut.
func TestLabRunInternet_Info_PortNotReportedYet_NoCableState(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.cableRouterToInternet(t)
	require.Equal(t, http.StatusOK, f.launchIn(t, "").Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	f.tt.labStateStatus = http.StatusServiceUnavailable

	assert.Empty(t, f.labCables(t, run.ID))
}
