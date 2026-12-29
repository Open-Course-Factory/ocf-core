package scenarios_test

// A trainer prepares a lab's runs for their whole class ahead of the slot
// (/teacher/groups/:groupId/scenarios/:scenarioId/prepare): each learner's run
// is launched as their own launch would launch it, a few at a time per server.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configModels "soli/formations/src/configuration/models"
	entityManagementModels "soli/formations/src/entityManagement/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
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
	// Last, after the wait below: a queue left polling would claim the next
	// test's preparations.
	t.Cleanup(ctrl.StopPreparing)
	t.Cleanup(func() { f.waitForTheQueue(t) })
	return f
}

// addLearner adds a learner to the class and its organization, with a plan
// of their own that holds the lab.
func (f classPrepareFixture) addLearner(t *testing.T) string {
	t.Helper()
	return f.addLearnerWithID(t, "lab-learner-"+uuid.NewString()[:8])
}

// addLearnerWithID is addLearner for a learner of the given id.
func (f classPrepareFixture) addLearnerWithID(t *testing.T, learner string) string {
	t.Helper()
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
		assert.True(t, run.ClockStartsOnOpen, "the run's clock waits for its learner")
	}
	assert.Len(t, f.tt.labBodies, 2, "one lab run per learner")
}

// holdLabRuns makes the terminal service hold each lab run it is asked for
// until release is closed, and reports each one on arrived.
func (f classPrepareFixture) holdLabRuns() (arrived chan struct{}, release chan struct{}) {
	arrived, release = make(chan struct{}, 8), make(chan struct{})
	f.tt.mu.Lock()
	f.tt.onLab = func() { arrived <- struct{}{}; <-release }
	f.tt.mu.Unlock()
	return arrived, release
}

func waitFor(t *testing.T, arrived chan struct{}) {
	t.Helper()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("no lab run was asked for")
	}
}

func statusesOf(preparations map[string]models.LabPreparation) map[string]int {
	counts := map[string]int{}
	for _, p := range preparations {
		counts[p.Status]++
	}
	return counts
}

// With one slot per server, the second learner waits while the first's run
// is being built.
func TestPrepareClassLab_OneSlot_SecondLearnerWaitsForTheFirst(t *testing.T) {
	t.Setenv("LAB_PREPARE_CONCURRENCY", "1")
	f := newClassPrepareFixture(t)
	f.addLearner(t)
	arrived, release := f.holdLabRuns()

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)
	require.Equal(t, http.StatusAccepted, code, string(body))
	waitFor(t, arrived)

	assert.Equal(t, map[string]int{models.LabPreparationPreparing: 1, models.LabPreparationWaiting: 1}, statusesOf(f.preparations(t)))
	close(release)
	f.waitForTheQueue(t)
	assert.Equal(t, map[string]int{models.LabPreparationReady: 2}, statusesOf(f.preparations(t)))
}

// A learner the launch refuses is reported with the launch check's reason,
// and nothing is built for them; the others are prepared all the same.
func TestPrepareClassLab_LearnerWithoutPlan_RefusedWithTheReason(t *testing.T) {
	f := newClassPrepareFixture(t)
	second := f.addLearner(t)
	require.NoError(t, f.db.Where("user_id = ?", f.learner).Delete(&paymentModels.UserSubscription{}).Error)

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)

	require.Equal(t, http.StatusAccepted, code, string(body))
	f.waitForTheQueue(t)
	preparations := f.preparations(t)
	assert.Equal(t, models.LabPreparationRefused, preparations[f.learner].Status)
	assert.Equal(t, "no_plan", preparations[f.learner].Reason)
	assert.Equal(t, models.LabPreparationReady, preparations[second].Status)
	var runs int64
	f.db.Model(&models.ScenarioSession{}).Where("user_id = ?", f.learner).Count(&runs)
	assert.Zero(t, runs)
}

// A learner who already launched the lab keeps their run: it is ready.
func TestPrepareClassLab_LearnerAlreadyRunningTheLab_ReadyWithTheirRun(t *testing.T) {
	f := newClassPrepareFixture(t)
	require.Equal(t, http.StatusOK, f.launch(t).Code)

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)

	require.Equal(t, http.StatusAccepted, code, string(body))
	f.waitForTheQueue(t)
	prepared := f.preparations(t)[f.learner]
	assert.Equal(t, models.LabPreparationReady, prepared.Status)
	assert.Equal(t, "session_exists", prepared.Reason)
	assert.Len(t, f.tt.labBodies, 1, "no second lab run")
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "id = ?", *prepared.ScenarioSessionID).Error)
	assert.False(t, run.ClockStartsOnOpen, "the learner's own run already has its clock running")
}

// Cancelling stops the learners still waiting; the run being built goes on.
func TestPrepareClassLab_Cancel_StopsTheLearnersStillWaiting(t *testing.T) {
	t.Setenv("LAB_PREPARE_CONCURRENCY", "1")
	f := newClassPrepareFixture(t)
	f.addLearner(t)
	arrived, release := f.holdLabRuns()
	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)
	require.Equal(t, http.StatusAccepted, code, string(body))
	waitFor(t, arrived)

	code, body = f.call(t, http.MethodDelete, "prepare", f.trainer)

	require.Equal(t, http.StatusOK, code, string(body))
	close(release)
	f.waitForTheQueue(t)
	assert.Equal(t, map[string]int{models.LabPreparationReady: 1, models.LabPreparationCancelled: 1}, statusesOf(f.preparations(t)))
	assert.Len(t, f.tt.labBodies, 1, "the cancelled learner's run is never asked for")
}

// Preparing again leaves a learner under way alone and adds none twice.
func TestPrepareClassLab_PreparedTwice_EachLearnerOnce(t *testing.T) {
	t.Setenv("LAB_PREPARE_CONCURRENCY", "1")
	f := newClassPrepareFixture(t)
	f.addLearner(t)
	arrived, release := f.holdLabRuns()
	f.call(t, http.MethodPost, "prepare", f.trainer)
	waitFor(t, arrived)

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)

	require.Equal(t, http.StatusAccepted, code, string(body))
	close(release)
	f.waitForTheQueue(t)
	var rows int64
	f.db.Model(&models.LabPreparation{}).Count(&rows)
	assert.EqualValues(t, 2, rows)
	assert.Len(t, f.tt.labBodies, 2)
}

func TestPrepareClassLab_LabNotAssignedToTheClass_NotFound(t *testing.T) {
	f := newClassPrepareFixture(t)
	require.NoError(t, f.db.Where("scenario_id = ?", f.lab.ID).Delete(&models.ScenarioAssignment{}).Error)

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)

	assert.Equal(t, http.StatusNotFound, code, string(body))
	var rows int64
	f.db.Model(&models.LabPreparation{}).Count(&rows)
	assert.Zero(t, rows)
}

// The class's launch check judges every learner as the launch check does
// one, in one request.
func TestClassLaunchCheck_OneVerdictPerLearner(t *testing.T) {
	f := newClassPrepareFixture(t)
	second := f.addLearner(t)
	require.NoError(t, f.db.Where("user_id = ?", second).Delete(&paymentModels.UserSubscription{}).Error)

	code, body := f.call(t, http.MethodGet, "launch-check", f.trainer)

	require.Equal(t, http.StatusOK, code, string(body))
	var checks []map[string]any
	require.NoError(t, json.Unmarshal(body, &checks))
	byLearner := map[string]map[string]any{}
	for _, check := range checks {
		byLearner[check["user_id"].(string)] = check
	}
	require.Len(t, byLearner, 2)
	assert.Equal(t, true, byLearner[f.learner]["fits_now"])
	assert.Equal(t, false, byLearner[second]["can_launch"])
	assert.Equal(t, "no_plan", byLearner[second]["reason"])
	assert.Empty(t, f.tt.labBodies, "a check builds nothing")
}

// The learner lands in the prepared run: their own launch is told they have
// one, and their lab card points at it.
func TestPrepareClassLab_LearnerFindsThePreparedRun(t *testing.T) {
	f := newClassPrepareFixture(t)
	f.call(t, http.MethodPost, "prepare", f.trainer)
	f.waitForTheQueue(t)
	prepared := f.preparations(t)[f.learner]
	require.Equal(t, models.LabPreparationReady, prepared.Status)

	launch := f.launch(t)

	assert.Equal(t, http.StatusConflict, launch.Code, launch.Body.String())
	assert.Contains(t, launch.Body.String(), "session_exists")
	assert.Equal(t, prepared.ScenarioSessionID.String(), f.labCard(t, "organization_id="+f.orgID.String())["active_session_id"])
}

// A lab the learner's browser runs cannot be built ahead: it is left to them.
// Only a lab of one machine runs there.
func TestPrepareClassLab_LabInTheLearnersBrowser_LeftToTheLearner(t *testing.T) {
	f := newClassPrepareFixture(t)
	require.NoError(t, f.db.Where("scenario_id = ?", f.lab.ID).Delete(&models.ScenarioCable{}).Error)
	require.NoError(t, f.db.Where("scenario_id = ?", f.lab.ID).Delete(&models.ScenarioSwitch{}).Error)
	require.NoError(t, f.db.Where("scenario_id = ? AND name = ?", f.lab.ID, "router").Delete(&models.ScenarioMachine{}).Error)
	require.NoError(t, f.db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", f.lab.ID).Update("machine", "").Error)
	require.NoError(t, f.db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x", Enabled: true}).Error)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("local_machines", paymentModels.LocalMachinesAllowed).Error)
	require.NoError(t, f.db.Model(f.lab).Update("machine", models.ScenarioMachineLocal).Error)

	f.call(t, http.MethodPost, "prepare", f.trainer)

	f.waitForTheQueue(t)
	prepared := f.preparations(t)[f.learner]
	assert.Equal(t, models.LabPreparationRefused, prepared.Status)
	assert.Equal(t, "local_machine", prepared.Reason)
	var runs int64
	f.db.Model(&models.ScenarioSession{}).Where("user_id = ?", f.learner).Count(&runs)
	assert.Zero(t, runs)
}

// A run the learner already has that is still being built holds its slot
// until it is up, as a prepared one does.
func TestPrepareClassLab_LearnersRunStillBuilding_ReadyOnceBuilt(t *testing.T) {
	f := newClassPrepareFixture(t)
	terminal := "existing-" + uuid.NewString()[:8]
	require.NoError(t, f.db.Create(&terminalModels.Terminal{SessionID: terminal, UserID: f.learner,
		State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Hour)}).Error)
	run := models.ScenarioSession{ScenarioID: f.lab.ID, UserID: f.learner, TerminalSessionID: &terminal,
		Status: "provisioning", StartedAt: time.Now()}
	require.NoError(t, f.db.Create(&run).Error)

	f.call(t, http.MethodPost, "prepare", f.trainer)

	require.Eventually(t, func() bool {
		p := f.preparations(t)[f.learner]
		return p.Status == models.LabPreparationPreparing && p.ScenarioSessionID != nil && *p.ScenarioSessionID == run.ID
	}, 5*time.Second, 50*time.Millisecond, "the preparation follows the learner's run")
	require.NoError(t, f.db.Model(&run).Update("status", "active").Error)
	f.waitForTheQueue(t)
	assert.Equal(t, models.LabPreparationReady, f.preparations(t)[f.learner].Status)
	assert.Empty(t, f.tt.labBodies, "no second run")
}

// A run whose machines are gone is rebuilt only when the learner opens it:
// it is not ready, and the trainer is told why.
func TestPrepareClassLab_LearnersRunToRebuild_NotReady(t *testing.T) {
	f := newClassPrepareFixture(t)
	gone := "gone-" + uuid.NewString()[:8]
	require.NoError(t, f.db.Create(&models.ScenarioSession{ScenarioID: f.lab.ID, UserID: f.learner, TerminalSessionID: &gone,
		Status: "active", StartedAt: time.Now()}).Error)

	f.call(t, http.MethodPost, "prepare", f.trainer)

	f.waitForTheQueue(t)
	prepared := f.preparations(t)[f.learner]
	assert.Equal(t, models.LabPreparationRefused, prepared.Status)
	assert.Equal(t, "session_needs_rebuild", prepared.Reason)
	assert.Empty(t, f.tt.labBodies)
}

// Preparing builds the class's runs on the trainer's initiative, as
// bulk-start does: a trainer whose payment is overdue beyond grace prepares
// nothing.
func TestPrepareClassLab_TrainerPastDue_PaymentRequiredAndNothingQueued(t *testing.T) {
	f := newClassPrepareFixture(t)
	seedPastDuePlan(t, f.db, f.trainer)

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)

	require.Equal(t, http.StatusPaymentRequired, code, string(body))
	assert.Contains(t, string(body), "subscription_past_due")
	assert.Empty(t, f.preparations(t))
}

// The learner's first console attach starts a prepared run's clock: every
// machine of the run gets its plan duration again, from then.
func TestPrepareClassLab_LearnersFirstConsoleAttach_StartsTheRunsClock(t *testing.T) {
	f := newClassPrepareFixture(t)
	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)
	require.Equal(t, http.StatusAccepted, code, string(body))
	f.waitForTheQueue(t)
	prepared := f.preparations(t)[f.learner]
	require.NotNil(t, prepared.ScenarioSessionID)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "id = ?", *prepared.ScenarioSessionID).Error)
	var machines []string
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("lab_run_id = (?)",
		f.db.Model(&terminalModels.Terminal{}).Select("lab_run_id").Where("session_id = ?", *run.TerminalSessionID)).
		Pluck("session_id", &machines).Error)
	require.NotEmpty(t, machines)
	require.NoError(t, f.db.Model(&run).Update("started_at", time.Now().Add(-time.Hour)).Error)

	opened := time.Now()
	terminalServices.ReportConsoleAttach(*run.TerminalSessionID)

	var restarted []string
	f.tt.mu.Lock()
	defer f.tt.mu.Unlock()
	for _, call := range f.tt.otherCalls {
		if strings.HasSuffix(call, "/expiry") {
			restarted = append(restarted, strings.TrimSuffix(strings.TrimPrefix(call, "POST /1.0/sessions/"), "/expiry"))
		}
	}
	assert.ElementsMatch(t, machines, restarted)
	require.NoError(t, f.db.First(&run, "id = ?", run.ID).Error)
	assert.WithinDuration(t, opened, run.StartedAt, 5*time.Second)
	assert.False(t, run.ClockStartsOnOpen)
}
