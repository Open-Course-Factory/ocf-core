package scenarios_test

// GET /scenarios/:id/launch-check?user_id= tells a trainer whether one of
// their learners can launch a lab, judged by the launch's own gate for that
// learner, and why not.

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
	"gorm.io/gorm"

	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/payment/catalog"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// launchCheckFixture is a lab run fixture whose lab belongs to an
// organization, written by a trainer, on a plan that writes labs, who manages
// the class the learner is in.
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
	grantLabAuthoring(t, f.db, f.trainer)
	addOrgMember(t, f.db, f.orgID, f.learner, "member")
	f.groupID = createTestGroupInOrg(t, f.db, f.orgID, f.trainer)
	addGroupMember(t, f.db, f.groupID, f.learner, "member")
	seatOnTheClass(t, f.db, f.groupID, f.learner)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).
		Updates(map[string]any{"organization_id": f.orgID, "created_by_id": f.trainer, "is_public": false}).Error)
	createScenarioAssignment(t, f.db, f.lab.ID, &f.groupID, nil, "group")
	return f
}

// seatOnTheClass turns the plans userID holds into seats of a batch linked to
// the class: in a team organization, a learner's plan applies only as a seat
// the organization pays for.
func seatOnTheClass(t *testing.T, db *gorm.DB, groupID uuid.UUID, userID string) {
	t.Helper()
	var sub paymentModels.UserSubscription
	require.NoError(t, db.Where("user_id = ?", userID).First(&sub).Error)
	batch := paymentModels.SubscriptionBatch{PurchaserUserID: "batch-buyer", SubscriptionPlanID: sub.SubscriptionPlanID,
		GroupID: &groupID, StripeSubscriptionID: "sub_" + uuid.NewString(), TotalQuantity: 1, AssignedQuantity: 1, Status: "active"}
	require.NoError(t, db.Create(&batch).Error)
	require.NoError(t, db.Model(&paymentModels.UserSubscription{}).Where("user_id = ?", userID).
		Updates(map[string]any{"subscription_batch_id": batch.ID, "subscription_type": "assigned"}).Error)
}

// seatPaidByTheOrg turns the plans userID holds into seats on a new class of
// the organization.
func seatPaidByTheOrg(t *testing.T, db *gorm.DB, orgID uuid.UUID, userID string) {
	t.Helper()
	seatOnTheClass(t, db, createTestGroupInOrg(t, db, orgID, "seat-class-owner"), userID)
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
	assert.Equal(t, "seat", plan["source"], "the trainer sees who provides the learner's machines")
	assert.Equal(t, "Test Org", plan["source_name"])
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

// A plan that cannot hold the lab's machines together is no budget the
// learner can free: the check says so, with what the lab needs and what the
// plan holds.
func TestLaunchCheck_PlanSmallerThanTheLab_CannotLaunch(t *testing.T) {
	f := newLaunchCheckFixture(t)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Updates(map[string]any{"max_cpu": 1000, "max_memory_mb": 600}).Error)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, false, body["can_launch"])
	assert.Equal(t, "size_over_plan", body["reason"])
	assert.Equal(t, false, body["fits_now"])
	assert.EqualValues(t, 2, body["needs"].(map[string]any)["machines"])
	assert.EqualValues(t, 600, body["plan"].(map[string]any)["max_memory_mb"])
}

// What the learner runs now does not decide whether the lab fits them: it
// only says the launch would wait for them to stop something.
func TestLaunchCheck_BudgetBusyWithAnotherSession_CanLaunchButNotNow(t *testing.T) {
	f := newLaunchCheckFixture(t)
	require.NoError(t, f.db.Create(&terminalModels.Terminal{SessionID: "other-" + uuid.NewString(), UserID: f.learner,
		State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Hour), SizeCPU: 7000, SizeMemoryMB: 7000}).Error)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, true, body["can_launch"], body)
	assert.Equal(t, false, body["fits_now"])
	assert.Equal(t, "budget_exhausted", body["now_reason"])
}

// A run the learner already has is resumed, not launched again.
func TestLaunchCheck_RunInProgress_CanLaunchButNotNow(t *testing.T) {
	f := newLaunchCheckFixture(t)
	require.Equal(t, http.StatusOK, f.launch(t).Code)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, true, body["can_launch"], body)
	assert.Equal(t, "session_exists", body["now_reason"])
}

// The learner's used exam attempt refuses them whatever runs.
func TestLaunchCheck_ExamAlreadySubmitted_CannotLaunch(t *testing.T) {
	f := newLaunchCheckFixture(t)
	addExamQuizStep(t, f.db, f.lab.ID)
	seedExamRun(t, f.db, f.lab.ID, f.learner, "completed", true, false)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, false, body["can_launch"])
	assert.Equal(t, "exam_already_submitted", body["reason"])
}

// Without a plan in the organization the run goes to, nothing launches.
func TestLaunchCheck_LearnerWithoutAPlan_CannotLaunch(t *testing.T) {
	f := newLaunchCheckFixture(t)
	require.NoError(t, f.db.Where("user_id = ?", f.learner).Delete(&paymentModels.UserSubscription{}).Error)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, false, body["can_launch"])
	assert.Equal(t, "no_plan", body["reason"])
	assert.Nil(t, body["plan"])
}

// A lab assigned to a class of another organization runs in the class's
// organization, as the class's preparation launches it: the check judges the
// learner there.
func TestLaunchCheck_LabAssignedToAClassOfAnotherOrganization_JudgedInTheClasssOrganization(t *testing.T) {
	f := newLaunchCheckFixture(t)
	classOrg := createTestOrg(t, f.db, "class-org-owner")
	addOrgMember(t, f.db, classOrg, f.trainer, "teacher")
	addOrgMember(t, f.db, classOrg, f.learner, "member")
	class := createTestGroupInOrg(t, f.db, classOrg, f.trainer)
	addGroupMember(t, f.db, class, f.learner, "member")
	createScenarioAssignment(t, f.db, f.lab.ID, &class, nil, "group")
	require.NoError(t, f.db.Where("group_id = ? AND user_id = ?", f.groupID, f.learner).Delete(&groupModels.GroupMember{}).Error)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, classOrg.String(), body["organization_id"])
}

// Only someone who manages the lab checks it, even for a learner of theirs.
func TestLaunchCheck_TeacherWhoDoesNotManageTheLab_Refused(t *testing.T) {
	f := newLaunchCheckFixture(t)
	other := "other-teacher-" + uuid.NewString()[:8]
	addOrgMember(t, f.db, f.orgID, other, "teacher")
	addGroupMember(t, f.db, f.groupID, other, "manager")

	code, body := f.check(t, other, f.learner)

	assert.Equal(t, http.StatusForbidden, code, body)
}

// A feature the lab's machine needs and the learner's plan does not include
// refuses the launch, as the session's own start would.
func TestLaunchCheck_FeatureThePlanLeavesOut_CannotLaunch(t *testing.T) {
	f := newLaunchCheckFixture(t)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("id = ?", f.lab.MainMachine().MachineTemplateID).
		Update("required_features", `["network"]`).Error)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("network_access_enabled", false).Error)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, false, body["can_launch"], body)
	assert.Equal(t, "not_in_plan", body["reason"])
}

// The launch refuses that machine too, with the code the check names.
func TestLaunchLab_FeatureThePlanLeavesOut_RefusedNotInPlan(t *testing.T) {
	f := newLaunchCheckFixture(t)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("id = ?", f.lab.MainMachine().MachineTemplateID).
		Update("required_features", `["network"]`).Error)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("network_access_enabled", false).Error)

	w := f.launch(t)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"reason":"not_in_plan"`)
	assert.Empty(t, f.tt.labBodies)
}

// A learner whose payment is overdue beyond grace starts nothing.
func TestLaunchCheck_PaymentOverdue_CannotLaunch(t *testing.T) {
	f := newLaunchCheckFixture(t)
	longAgo := time.Now().AddDate(0, -3, 0)
	require.NoError(t, f.db.Model(&paymentModels.UserSubscription{}).Where("user_id = ?", f.learner).
		Updates(map[string]any{"status": "past_due", "past_due_since": longAgo}).Error)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, false, body["can_launch"])
	assert.Equal(t, "subscription_past_due", body["reason"])
}

// An organization's manager checks any member of it, in a class or not, and
// nobody outside it.
func TestLaunchCheck_OrganizationManager_ChecksItsMembersOnly(t *testing.T) {
	f := newLaunchCheckFixture(t)
	manager := "org-manager-" + uuid.NewString()[:8]
	addOrgMember(t, f.db, f.orgID, manager, "manager")
	grantLabAuthoring(t, f.db, manager)
	member := "classless-" + uuid.NewString()[:8]
	addOrgMember(t, f.db, f.orgID, member, "member")

	code, body := f.check(t, manager, member)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, f.orgID.String(), body["organization_id"])

	code, _ = f.check(t, manager, "outsider-"+uuid.NewString()[:8])
	assert.Equal(t, http.StatusForbidden, code)
}

// A platform lab runs in the organization of the learner's class.
func TestLaunchCheck_PlatformLab_RunsInTheClassOrganization(t *testing.T) {
	f := newLaunchCheckFixture(t)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("organization_id", nil).Error)

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, f.orgID.String(), body["organization_id"])
	assert.Equal(t, true, body["can_launch"], body)
}

// A learner in two of the trainer's classes is judged in the one that runs
// the lab: the class an open assignment of it reaches.
func TestLaunchCheck_PlatformLab_LearnerInTwoClasses_JudgedWhereTheLabIsAssigned(t *testing.T) {
	f := newLaunchCheckFixture(t)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("organization_id", nil).Error)
	require.NoError(t, f.db.Where("scenario_id = ?", f.lab.ID).Delete(&models.ScenarioAssignment{}).Error)
	otherOrg := createTestOrg(t, f.db, "other-owner")
	otherClass := createTestGroupInOrg(t, f.db, otherOrg, f.trainer)
	addGroupMember(t, f.db, otherClass, f.learner, "member")
	createScenarioAssignment(t, f.db, f.lab.ID, &otherClass, nil, "group")

	code, body := f.check(t, f.trainer, f.learner)

	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, otherOrg.String(), body["organization_id"])
}

// An unreachable terminal service says nothing about the learner: the check
// answers that it cannot tell, not that they cannot launch.
func TestLaunchCheck_TerminalServiceUnreachable_Answers503(t *testing.T) {
	f := newLaunchCheckFixture(t)
	f.tt.catalogStatus = http.StatusBadGateway

	code, body := f.check(t, f.trainer, f.learner)

	assert.Equal(t, http.StatusServiceUnavailable, code, body)
	assert.NotContains(t, body, "can_launch")
}
