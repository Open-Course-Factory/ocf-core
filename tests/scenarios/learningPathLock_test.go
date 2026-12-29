package scenarios_test

// A locked learning path (#713) opens its labs in order to its followers:
// lab N waits for the follower to complete lab N-1.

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

	auditModels "soli/formations/src/audit/models"
	paymentModels "soli/formations/src/payment/models"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
)

// seedRunOfLab gives userID a run of the lab in status, a preview or not.
func seedRunOfLab(t *testing.T, db *gorm.DB, labID uuid.UUID, userID, status string, preview bool) {
	t.Helper()
	require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: labID, UserID: userID, Status: status,
		IsPreview: preview, StartedAt: time.Now()}).Error)
}

// followPath records that userID follows the path.
func followPath(t *testing.T, db *gorm.DB, userID string, pathID uuid.UUID) models.LearningPathFollow {
	t.Helper()
	follow := models.LearningPathFollow{UserID: userID, LearningPathID: pathID}
	require.NoError(t, db.Create(&follow).Error)
	return follow
}

type lockedPathFixture struct {
	db                  *gorm.DB
	first, second, last models.Scenario
	path                models.LearningPath
}

// newLockedPathFixture is a public locked path of three labs that
// solo-learner, whose plan follows paths, follows.
func newLockedPathFixture(t *testing.T) lockedPathFixture {
	t.Helper()
	db := freshTestDB(t)
	f := lockedPathFixture{db: db, first: publicLab(t, db, "first"), second: publicLab(t, db, "second"), last: publicLab(t, db, "last")}
	f.path = seedLearningPath(t, db, models.LearningPath{Title: "Linux basics", IsPublic: true, LockedOrder: true,
		ScenarioIDs: []uuid.UUID{f.first.ID, f.second.ID, f.last.ID}})
	subscribeToPathsPlan(t, db, "solo-learner", true)
	followPath(t, db, "solo-learner", f.path.ID)
	return f
}

func (f lockedPathFixture) lockOn(t *testing.T, lab models.Scenario) *scenarioHooks.PathLock {
	t.Helper()
	lock, err := scenarioHooks.PathLockOf(f.db, "solo-learner", asMember, lab.ID)
	require.NoError(t, err)
	return lock
}

// Lab 2 waits for lab 1; a preview or an unfinished run of lab 1 does not
// count, a completed one opens lab 2, and lab 3 then waits for lab 2.
func TestPathLock_LabWaitsForThePreviousOneCompleted(t *testing.T) {
	f := newLockedPathFixture(t)
	assert.Nil(t, f.lockOn(t, f.first), "the first lab is open")
	seedRunOfLab(t, f.db, f.first.ID, "solo-learner", "completed", true)
	seedRunOfLab(t, f.db, f.first.ID, "solo-learner", "active", false)

	lock := f.lockOn(t, f.second)
	require.NotNil(t, lock)
	assert.Equal(t, f.path.ID, lock.PathID)
	assert.Equal(t, f.first.ID, lock.PreviousLab.ID)
	assert.Equal(t, "first", lock.PreviousLab.Title)

	seedRunOfLab(t, f.db, f.first.ID, "solo-learner", "completed", false)
	assert.Nil(t, f.lockOn(t, f.second))
	require.NotNil(t, f.lockOn(t, f.last))
	assert.Equal(t, f.second.ID, f.lockOn(t, f.last).PreviousLab.ID)
}

// A lab completed before following the path counts.
func TestPathLock_ALabCompletedBeforeFollowingCounts(t *testing.T) {
	f := newLockedPathFixture(t)
	require.NoError(t, f.db.Where("user_id = ?", "solo-learner").Delete(&models.LearningPathFollow{}).Error)
	seedRunOfLab(t, f.db, f.first.ID, "solo-learner", "completed", false)
	followPath(t, f.db, "solo-learner", f.path.ID)

	assert.Nil(t, f.lockOn(t, f.second))
}

// Only a follower of a locked path is held: someone who does not follow it,
// who unfollowed it, or who lost the plan that reads it launches as before,
// and a path in suggested order never holds anyone.
func TestPathLock_HoldsOnlyTheFollowersOfALockedPath(t *testing.T) {
	f := newLockedPathFixture(t)
	subscribeToPathsPlan(t, f.db, "other-learner", true)
	lock, err := scenarioHooks.PathLockOf(f.db, "other-learner", asMember, f.second.ID)
	require.NoError(t, err)
	assert.Nil(t, lock, "not a follower")

	require.NoError(t, f.db.Model(&f.path).Update("locked_order", false).Error)
	assert.Nil(t, f.lockOn(t, f.second), "suggested order")
	require.NoError(t, f.db.Model(&f.path).Update("locked_order", true).Error)
	require.NotNil(t, f.lockOn(t, f.second))

	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Plan of solo-learner").Update("learning_paths_enabled", false).Error)
	assert.Nil(t, f.lockOn(t, f.second), "the plan no longer reads the path")
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Plan of solo-learner").Update("learning_paths_enabled", true).Error)

	require.NoError(t, f.db.Where("user_id = ?", "solo-learner").Delete(&models.LearningPathFollow{}).Error)
	assert.Nil(t, f.lockOn(t, f.second), "unfollowed")
}

// A lab gone from the path, deleted or archived, holds nothing back: the lab
// after it waits for the one before it instead, or for none.
func TestPathLock_ALabGoneFromThePathHoldsNothingBack(t *testing.T) {
	f := newLockedPathFixture(t)
	require.NoError(t, f.db.Delete(&f.second).Error)
	lock := f.lockOn(t, f.last)
	require.NotNil(t, lock)
	assert.Equal(t, f.first.ID, lock.PreviousLab.ID, "the deleted second lab is skipped")

	require.NoError(t, f.db.Model(&f.first).Update("archived_at", time.Now()).Error)
	assert.Nil(t, f.lockOn(t, f.last), "with the first archived too, the last lab opens the path")
}

// The launch itself refuses a locked lab, wherever it is launched from, with
// the code path_locked and the lab to complete first; once that lab is
// completed, the launch goes through.
func TestLaunch_LockedPathRefusesTheNextLabUntilThePreviousIsCompleted(t *testing.T) {
	f := newLabRunFixture(t, true)
	first := publicLab(t, f.db, "first-steps")
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Linux basics", IsPublic: true, LockedOrder: true,
		ScenarioIDs: []uuid.UUID{first.ID, f.lab.ID}})
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("learning_paths_enabled", true).Error)
	followPath(t, f.db, f.learner, path.ID)

	w := f.launch(t)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var refusal map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refusal))
	assert.Equal(t, "path_locked", refusal["reason"])
	assert.Equal(t, "follow", refusal["source"])
	assert.Equal(t, first.ID.String(), refusal["previous_scenario_id"])
	assert.Equal(t, path.ID.String(), refusal["learning_path_id"])
	assert.Equal(t, `This lab opens once you have finished the lab "first-steps", the one before it in your learning path. `+
		`To do the labs in the order you choose, stop following this learning path.`, refusal["error_message"],
		"the message names the way out; the front words it in French from the reason")
	assert.Empty(t, f.tt.labBodies, "nothing was built")

	seedRunOfLab(t, f.db, first.ID, f.learner, "completed", false)
	w = f.launch(t)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// A run already launched goes on: following a locked path after starting a
// lab does not stop that run from moving to the servers.
func TestContinueOnServers_ALockedPathDoesNotHoldARunAlreadyLaunched(t *testing.T) {
	f := newBothRuntimesLab(t)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	run := f.learnersRun(t)
	first := publicLab(t, f.db, "first-steps")
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Linux basics", IsPublic: true, LockedOrder: true,
		ScenarioIDs: []uuid.UUID{first.ID, f.lab.ID}})
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("learning_paths_enabled", true).Error)
	followPath(t, f.db, f.learner, path.ID)

	w := f.continueOnServers(t, f.learner, run)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// A class assignment wins over a follow: a lab the learner's class has open
// for them now launches whatever their locked path says; once the assignment
// closes, the path holds the lab again.
func TestPathLock_AnOpenClassAssignmentWinsOverTheFollow(t *testing.T) {
	f := newLockedPathFixture(t)
	school := createTestOrg(t, f.db, "school-owner")
	class := createTestGroupInOrg(t, f.db, school, "school-trainer")
	addGroupMember(t, f.db, class, "solo-learner", "member")
	assignment := createScenarioAssignment(t, f.db, f.second.ID, &class, nil, "group")

	assert.Nil(t, f.lockOn(t, f.second), "the class has the lab open for them")

	require.NoError(t, f.db.Model(assignment).Update("deadline", time.Now().Add(-time.Hour)).Error)
	assert.NotNil(t, f.lockOn(t, f.second), "a closed assignment opens nothing")
}

// putPathOnClass assigns each lab of the path to the class, in the path.
func putPathOnClass(t *testing.T, db *gorm.DB, class uuid.UUID, path models.LearningPath) {
	t.Helper()
	for _, lab := range path.ScenarioIDs {
		a := createScenarioAssignment(t, db, lab, &class, nil, "group")
		require.NoError(t, db.Model(a).Update("learning_path_id", path.ID).Error)
	}
}

// A class's locked path holds its learners, who follow nothing and cannot
// read the path: lab 2 waits for their completed run of lab 1. The class's
// assignment exempts from follow locks only, never from its own path's.
func TestPathLock_AClassesLockedPathHoldsItsLearners(t *testing.T) {
	f := newClassPathFixture(t)
	require.NoError(t, f.db.Model(&f.path).Update("locked_order", true).Error)
	f.path.LockedOrder = true
	putPathOnClass(t, f.db, f.class, f.path)
	lockOn := func(lab models.Scenario) *scenarioHooks.PathLock {
		lock, err := scenarioHooks.PathLockOf(f.db, "school-learner", asMember, lab.ID)
		require.NoError(t, err)
		return lock
	}

	assert.Nil(t, lockOn(f.first))
	lock := lockOn(f.last)
	require.NotNil(t, lock)
	assert.Equal(t, f.path.ID, lock.PathID)
	assert.Equal(t, f.first.ID, lock.PreviousLab.ID)

	seedRunOfLab(t, f.db, f.first.ID, "school-learner", "completed", false)
	assert.Nil(t, lockOn(f.last))
}

// The class's launch check says, learner by learner, who the class's locked
// path still holds and behind which lab; a trainer's start ignores the order
// (decision 5), so it neither refuses them nor masks another refusal.
func TestClassLaunchCheck_SaysWhoTheClassPathStillHolds(t *testing.T) {
	f := newClassPrepareFixture(t)
	ahead := f.addLearner(t)
	first := createTestScenarioForOrg(t, f.db, f.orgID, "first-of-path")
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Networking", OrganizationID: &f.orgID, CreatedByID: f.trainer,
		LockedOrder: true, ScenarioIDs: []uuid.UUID{first.ID, f.lab.ID}})
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("group_id = ?", f.groupID).Update("learning_path_id", path.ID).Error)
	assignFirstOfPath(t, f.db, first.ID, f.groupID, path.ID)
	seedRunOfLab(t, f.db, first.ID, ahead, "completed", false)

	code, body := f.call(t, http.MethodGet, "launch-check", f.trainer)

	require.Equal(t, http.StatusOK, code, string(body))
	var checks []map[string]any
	require.NoError(t, json.Unmarshal(body, &checks))
	byLearner := map[string]map[string]any{}
	for _, check := range checks {
		byLearner[check["user_id"].(string)] = check
	}
	held := byLearner[f.learner]
	assert.Equal(t, true, held["fits_now"], "the trainer's start ignores the order")
	require.NotNil(t, held["path_lock"], held)
	lock := held["path_lock"].(map[string]any)
	assert.Equal(t, path.ID.String(), lock["learning_path_id"])
	assert.Equal(t, first.ID.String(), lock["previous_scenario_id"])
	assert.Equal(t, first.Title, lock["previous_scenario_title"])
	assert.Nil(t, byLearner[ahead]["path_lock"], "a learner who completed lab 1 is not held")
}

// A learner held by their class's path is told which lab comes first, not to
// stop following: they cannot unfollow a class's path.
func TestLaunch_AClassPathsRefusalSaysItIsTheClasss(t *testing.T) {
	f := newLaunchCheckFixture(t)
	first := createTestScenarioForOrg(t, f.db, f.orgID, "first-of-path")
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Networking", OrganizationID: &f.orgID, CreatedByID: f.trainer,
		LockedOrder: true, ScenarioIDs: []uuid.UUID{first.ID, f.lab.ID}})
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("group_id = ?", f.groupID).Update("learning_path_id", path.ID).Error)
	assignFirstOfPath(t, f.db, first.ID, f.groupID, path.ID)

	w := f.launch(t)

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var refusal map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refusal))
	assert.Equal(t, "path_locked", refusal["reason"])
	assert.Equal(t, "class", refusal["source"])
	assert.Contains(t, refusal["error_message"], first.Title)
	assert.NotContains(t, refusal["error_message"], "stop following")
}

// A trainer preparing a lab for the class ignores the class path's order
// (decision 5): the learner it still holds gets their run all the same, and
// the start past the lock leaves one audit row about them, the learner as its
// target so erasing them clears it. A learner the start did not reach has
// none.
func TestPrepareClassLab_StartsPastTheClassPathsLockAndAuditsIt(t *testing.T) {
	f := newClassPrepareFixture(t)
	held := f.addLearnerWithID(t, uuid.NewString())
	unplanned := f.addLearnerWithID(t, uuid.NewString())
	require.NoError(t, f.db.Where("user_id = ?", unplanned).Delete(&paymentModels.UserSubscription{}).Error)
	first := createTestScenarioForOrg(t, f.db, f.orgID, "first-of-path")
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Networking", OrganizationID: &f.orgID, CreatedByID: f.trainer,
		LockedOrder: true, ScenarioIDs: []uuid.UUID{first.ID, f.lab.ID}})
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("group_id = ?", f.groupID).Update("learning_path_id", path.ID).Error)
	assignFirstOfPath(t, f.db, first.ID, f.groupID, path.ID)

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)

	require.Equal(t, http.StatusAccepted, code, string(body))
	f.waitForTheQueue(t)
	assert.Equal(t, models.LabPreparationReady, f.preparations(t)[held].Status, "the trainer's start ignores the order")
	var rows []auditModels.AuditLog
	require.NoError(t, f.db.Where("event_type = ?", auditModels.AuditEventLearningPathLockBypassed).Find(&rows).Error)
	targets := map[string]auditModels.AuditLog{}
	for _, row := range rows {
		if row.TargetID != nil {
			targets[row.TargetID.String()] = row
		}
	}
	require.Contains(t, targets, held)
	assert.NotContains(t, targets, unplanned, "a learner the start did not reach")
	row := targets[held]
	assert.Equal(t, "user", row.TargetType)
	assert.NotContains(t, row.Metadata, held, "the learner is the target, never in the metadata")
	details := pathAudit(t, row)
	require.NotNil(t, details.LearningPathID)
	assert.Equal(t, path.ID, *details.LearningPathID)
	require.NotNil(t, details.ScenarioID)
	assert.Equal(t, f.lab.ID, *details.ScenarioID)
	assert.Equal(t, []uuid.UUID{f.groupID}, details.ClassIDs)
}

// Each card of the learner's labs says what the launch would: the lab a
// locked path still holds them behind, and whether their class or a follow
// holds them; nothing on a lab nothing holds.
func TestCatalogue_EachCardSaysWhatHoldsTheLearner(t *testing.T) {
	db := freshTestDB(t)
	first, second := newLaunchableScenario(t, db, "class-first"), newLaunchableScenario(t, db, "class-second")
	class := newGroupWithMember(t, db, "locked-class", "card-learner")
	classPath := seedLearningPath(t, db, models.LearningPath{Title: "Class path", LockedOrder: true, ScenarioIDs: []uuid.UUID{first.ID, second.ID}})
	putPathOnClass(t, db, class.ID, classPath)
	followedFirst, followedSecond := publicLab(t, db, "followed-first"), publicLab(t, db, "followed-second")
	followed := seedLearningPath(t, db, models.LearningPath{Title: "Followed", IsPublic: true, LockedOrder: true,
		ScenarioIDs: []uuid.UUID{followedFirst.ID, followedSecond.ID}})
	subscribeToPathsPlan(t, db, "card-learner", true)
	followPath(t, db, "card-learner", followed.ID)

	cards := availableCards(t, db, "card-learner")

	assert.NotContains(t, cards[first.ID.String()], "path_lock")
	held := cards[second.ID.String()]["path_lock"].(map[string]any)
	assert.Equal(t, classPath.ID.String(), held["learning_path_id"])
	assert.Equal(t, first.ID.String(), held["previous_scenario_id"])
	assert.Equal(t, first.Title, held["previous_scenario_title"])
	assert.Equal(t, "class", held["source"])
	byFollow := cards[followedSecond.ID.String()]["path_lock"].(map[string]any)
	assert.Equal(t, "follow", byFollow["source"])
	assert.Equal(t, followedFirst.ID.String(), byFollow["previous_scenario_id"])
}

// A lab the trainer switched off in the class no longer holds the next one:
// lab 3 waits for lab 1, the nearest earlier lab the class still runs.
func TestPathLock_ALabSwitchedOffInTheClassHoldsNothingBack(t *testing.T) {
	f := newClassPathFixture(t)
	third := *createTestScenarioForOrg(t, f.db, f.school, "school-lab-three")
	f.path.ScenarioIDs = []uuid.UUID{f.first.ID, f.last.ID, third.ID}
	f.path.LockedOrder = true
	require.NoError(t, f.db.Save(&f.path).Error)
	putPathOnClass(t, f.db, f.class, f.path)
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("group_id = ? AND scenario_id = ?", f.class, f.last.ID).
		Update("is_active", false).Error)

	lock, err := scenarioHooks.PathLockOf(f.db, "school-learner", asMember, third.ID)
	require.NoError(t, err)
	require.NotNil(t, lock)
	assert.Equal(t, f.first.ID, lock.PreviousLab.ID)
	classLocks, err := scenarioHooks.ClassPathLocks(f.db, f.class, third.ID, []string{"school-learner"})
	require.NoError(t, err)
	require.Contains(t, classLocks, "school-learner")
	assert.Equal(t, f.first.ID, classLocks["school-learner"].PreviousLab.ID, "the class's check says the same")
}

// assignFirstOfPath assigns the path's first lab to the class, in the path:
// a lab of the path the class does not run orders nothing.
func assignFirstOfPath(t *testing.T, db *gorm.DB, labID, classID, pathID uuid.UUID) {
	t.Helper()
	a := createScenarioAssignment(t, db, labID, &classID, nil, "group")
	require.NoError(t, db.Model(a).Update("learning_path_id", pathID).Error)
}

// checkLaunchOf asks, as caller, whether learner can launch lab.
func (f launchCheckFixture) checkLaunchOf(t *testing.T, caller, learner string, labID uuid.UUID) (int, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", caller); c.Set("userRoles", []string{"member"}); c.Next() })
	router.GET("/api/v1/scenarios/:id/launch-check", scenarioController.NewScenarioLaunchController(f.db).LaunchCheck)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenarios/"+labID.String()+"/launch-check?user_id="+learner, nil))
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return w.Code, body
}

// The trainer of the learner's class checks a lab their class runs, one they
// do not manage included, and sees what holds the learner; the trainer of
// another class does not.
func TestLaunchCheck_TheLearnersClassTrainerChecksALabTheyDoNotManage(t *testing.T) {
	f := newLaunchCheckFixture(t)
	catalogueLab := publicLab(t, f.db, "catalogue-lab")
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Networking", OrganizationID: &f.orgID, CreatedByID: f.trainer,
		LockedOrder: true, ScenarioIDs: []uuid.UUID{f.lab.ID, catalogueLab.ID}})
	putPathOnClass(t, f.db, f.groupID, models.LearningPath{BaseModel: path.BaseModel, ScenarioIDs: []uuid.UUID{catalogueLab.ID}})
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("group_id = ?", f.groupID).Update("learning_path_id", path.ID).Error)
	otherTrainer := "other-trainer-" + uuid.NewString()[:8]
	addOrgMember(t, f.db, f.orgID, otherTrainer, "teacher")
	createTestGroupInOrg(t, f.db, f.orgID, otherTrainer)

	code, body := f.checkLaunchOf(t, f.trainer, f.learner, catalogueLab.ID)
	require.Equal(t, http.StatusOK, code, body)
	lock, held := body["path_lock"].(map[string]any)
	require.True(t, held, body)
	assert.Equal(t, f.lab.ID.String(), lock["previous_scenario_id"])

	code, body = f.checkLaunchOf(t, otherTrainer, f.learner, catalogueLab.ID)
	assert.Equal(t, http.StatusForbidden, code, body)
}
