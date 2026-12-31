package scenarios_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// teacher_live_progress_test.go — GET /teacher/groups/:groupId/live-progress,
// the merged per-learner class view (ocf-front #310). The endpoint joins three
// previously separate answers — supervision presence, scenario position, and
// assignment results — into one row per ACTIVE group member.
//
// The invariant these tests exist to protect: EVERY active LEARNER-role member
// gets a row. The view is used to invigilate exams, so a learner who has done
// nothing must appear as "not started", never vanish — while the teaching staff
// running the exam are not among the people being invigilated (#480).

// --- seeding helpers -------------------------------------------------------

// seedScenarioWithSteps creates a scenario with `titles` steps, ordered 0..n-1.
func seedScenarioWithSteps(t *testing.T, db *gorm.DB, name string, titles ...string) models.Scenario {
	t.Helper()
	scenario := models.Scenario{
		Name: name, Title: name, Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}), CreatedByID: "teacher-lp",
	}
	require.NoError(t, db.Create(&scenario).Error)
	for i, title := range titles {
		require.NoError(t, db.Create(&models.ScenarioStep{
			ScenarioID: scenario.ID, Order: i, Title: title, StepType: "terminal",
		}).Error)
	}
	return scenario
}

// seedStepProgress creates one scenario_step_progress row. completedAt nil means
// the step is still open.
func seedStepProgress(t *testing.T, db *gorm.DB, sessionID uuid.UUID, order int, status string, hints int, completedAt *time.Time) {
	t.Helper()
	require.NoError(t, db.Create(&models.ScenarioStepProgress{
		SessionID: sessionID, StepOrder: order, Status: status,
		HintsRevealed: hints, CompletedAt: completedAt,
	}).Error)
}

// liveProgressByUserID indexes the response so assertions name the learner they
// are about rather than a slice position.
func liveProgressByUserID(rows []services.LearnerLiveProgress) map[string]services.LearnerLiveProgress {
	byUser := make(map[string]services.LearnerLiveProgress, len(rows))
	for _, row := range rows {
		byUser[row.UserID] = row
	}
	return byUser
}

// --- service tests ---------------------------------------------------------

// TestGetGroupLiveProgress_JoinsPresenceStepAndHintsOnOneRow is the endpoint's
// reason to exist: a learner who is connected AND mid-scenario AND has used
// hints must carry all three facts on a SINGLE row, so the class view never has
// to fan out to three endpoints and join on the client.
func TestGetGroupLiveProgress_JoinsPresenceStepAndHintsOnOneRow(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "exam-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "student-live", groupModels.GroupMemberRoleMember)

	scenario := seedScenarioWithSteps(t, db, "lp-scenario", "Boot the box", "Find the flag", "Harden sshd")
	assignment := createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	// Connected: a running terminal in the GROUP's organization.
	createTerminalSession(t, db, "student-live", terminalModels.StateRunning, &orgID, time.Now().Add(time.Hour))

	// Mid-scenario: on step 1 of 3, having finished step 0 three minutes ago.
	startedAt := time.Now().Add(-10 * time.Minute)
	stepZeroDone := time.Now().Add(-3 * time.Minute)
	session := models.ScenarioSession{
		ScenarioID: scenario.ID, UserID: "student-live", Status: "active",
		CurrentStep: 1, StartedAt: startedAt,
	}
	require.NoError(t, db.Create(&session).Error)
	seedStepProgress(t, db, session.ID, 0, "completed", 1, &stepZeroDone)
	seedStepProgress(t, db, session.ID, 1, "active", 2, nil)

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)

	row := rows[0]
	assert.Equal(t, "student-live", row.UserID)
	assert.True(t, row.Connected, "a running terminal in the group's org means present")
	require.Len(t, row.Assignments, 1)

	progress := row.Assignments[0]
	assert.Equal(t, assignment.ID, progress.AssignmentID)
	assert.Equal(t, scenario.ID, progress.ScenarioID)
	assert.Equal(t, services.LearnerStatusInProgress, progress.Status)
	assert.Equal(t, 1, progress.CurrentStep)
	assert.Equal(t, "Find the flag", progress.CurrentStepTitle, "the title of the step they are ON, not the scenario title")
	assert.Equal(t, 3, progress.TotalSteps)
	assert.Equal(t, 3, progress.HintsUsed, "1 on step 0 + 2 on step 1")

	require.NotNil(t, progress.CurrentStepElapsedSeconds, "elapsed runs from the previous step's completion")
	assert.InDelta(t, 180, *progress.CurrentStepElapsedSeconds, 30)
}

// TestGetGroupLiveProgress_MemberWithNoSessionAndNoTerminal_StillGetsRow is the
// critical case. In an exam view a silently missing row hides a student who has
// not started — precisely the student the invigilator must notice.
func TestGetGroupLiveProgress_MemberWithNoSessionAndNoTerminal_StillGetsRow(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "silent-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "student-idle", groupModels.GroupMemberRoleMember)

	scenario := seedScenarioWithSteps(t, db, "untouched", "Step one", "Step two")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1, "a member who did nothing must still be listed")

	row := rows[0]
	assert.Equal(t, "student-idle", row.UserID)
	assert.False(t, row.Connected)
	assert.Nil(t, row.LastActivityAt)
	require.Len(t, row.Assignments, 1, "the assignment is reported as untouched, not omitted")

	progress := row.Assignments[0]
	assert.Equal(t, services.LearnerStatusNotStarted, progress.Status)
	assert.Nil(t, progress.SessionID)
	assert.Equal(t, 0, progress.HintsUsed)
	assert.Equal(t, 2, progress.TotalSteps, "total steps come from the scenario, not from a session")
	assert.Nil(t, progress.Grade)
}

// TestGetGroupLiveProgress_PersonalSession_ReportsNotConnected pins the org
// scoping: a terminal the learner launched OUTSIDE the group's organization
// (personal work, another org) is not supervisable and must not read as presence
// in this class. The predicate is models.SupervisableByGroupOrgScope, shared with
// the supervision wall.
func TestGetGroupLiveProgress_PersonalSession_ReportsNotConnected(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	otherOrgID := uuid.New()
	group := createClassGroup(t, db, "scoped-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "student-personal", groupModels.GroupMemberRoleMember)
	addGroupMember(t, db, group.ID, "student-otherorg", groupModels.GroupMemberRoleMember)

	// Personal session: no organization at all.
	createTerminalSession(t, db, "student-personal", terminalModels.StateRunning, nil, time.Now().Add(time.Hour))
	// A session running in a DIFFERENT org.
	createTerminalSession(t, db, "student-otherorg", terminalModels.StateRunning, &otherOrgID, time.Now().Add(time.Hour))

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)

	byUser := liveProgressByUserID(rows)
	assert.False(t, byUser["student-personal"].Connected, "a personal (NULL-org) session is never supervisable")
	assert.False(t, byUser["student-otherorg"].Connected, "another org's session is not visible to this class")
}

// TestGetGroupLiveProgress_ExpiredTerminal_ReportsNotConnected pins that presence
// uses models.RunningDisplayScope — the expiry-aware "alive right now" predicate
// — so a zombie row (state still 'running', tt-backend session long gone) does
// not show a learner as present.
func TestGetGroupLiveProgress_ExpiredTerminal_ReportsNotConnected(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "zombie-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "student-zombie", groupModels.GroupMemberRoleMember)
	addGroupMember(t, db, group.ID, "student-stopped", groupModels.GroupMemberRoleMember)

	createTerminalSession(t, db, "student-zombie", terminalModels.StateRunning, &orgID, time.Now().Add(-time.Minute))
	createTerminalSession(t, db, "student-stopped", terminalModels.StateStopped, &orgID, time.Now().Add(time.Hour))

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)

	byUser := liveProgressByUserID(rows)
	assert.False(t, byUser["student-zombie"].Connected, "past-expiry rows are not alive")
	assert.False(t, byUser["student-stopped"].Connected, "a stopped session is not a present learner")
}

// TestGetGroupLiveProgress_CompletedLearner_CarriesGradeAndHints verifies the
// end state of the exam view: a finished learner reports completed, their grade,
// and the hints they consumed getting there.
func TestGetGroupLiveProgress_CompletedLearner_CarriesGradeAndHints(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "graded-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "student-done", groupModels.GroupMemberRoleMember)

	scenario := seedScenarioWithSteps(t, db, "graded", "One", "Two")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	grade := 87.5
	completedAt := time.Now().Add(-time.Minute)
	session := models.ScenarioSession{
		ScenarioID: scenario.ID, UserID: "student-done", Status: "completed",
		CurrentStep: 1, StartedAt: time.Now().Add(-time.Hour),
		CompletedAt: &completedAt, Grade: &grade,
	}
	require.NoError(t, db.Create(&session).Error)
	seedStepProgress(t, db, session.ID, 0, "completed", 2, &completedAt)
	seedStepProgress(t, db, session.ID, 1, "completed", 1, &completedAt)

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Assignments, 1)

	progress := rows[0].Assignments[0]
	assert.Equal(t, services.LearnerStatusCompleted, progress.Status)
	require.NotNil(t, progress.Grade)
	assert.InDelta(t, 87.5, *progress.Grade, 0.01)
	assert.Equal(t, 3, progress.HintsUsed)
	assert.NotNil(t, progress.CompletedAt)
	assert.Nil(t, progress.CurrentStepElapsedSeconds, "a finished learner is not sitting on a step")
}

// TestGetGroupLiveProgress_PreviewSession_Ignored keeps the teacher view aligned
// with every other teacher aggregate: a trainer's own preview run is not a
// learner attempt.
func TestGetGroupLiveProgress_PreviewSession_Ignored(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "preview-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "student-preview", groupModels.GroupMemberRoleMember)

	scenario := seedScenarioWithSteps(t, db, "previewed", "Only step")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	require.NoError(t, db.Create(&models.ScenarioSession{
		ScenarioID: scenario.ID, UserID: "student-preview", Status: "active",
		CurrentStep: 0, StartedAt: time.Now(), IsPreview: true,
	}).Error)

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Assignments, 1)
	assert.Equal(t, services.LearnerStatusNotStarted, rows[0].Assignments[0].Status)
}

// TestGetGroupLiveProgress_InactiveMember_Excluded pins the population: ACTIVE
// memberships only, the same one every other teacher aggregate counts over.
func TestGetGroupLiveProgress_InactiveMember_Excluded(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "churn-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "student-active", groupModels.GroupMemberRoleMember)
	addGroupMember(t, db, group.ID, "student-left", groupModels.GroupMemberRoleMember)
	// GroupMember.IsActive carries `gorm:"default:true"`, so Create rewrites an
	// explicit false back to true — the membership has to be deactivated after
	// insert to model a learner who left.
	require.NoError(t, db.Model(&groupModels.GroupMember{}).
		Where("group_id = ? AND user_id = ?", group.ID, "student-left").
		UpdateColumn("is_active", false).Error)

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "student-active", rows[0].UserID)
}

// TestGetGroupLiveProgress_StaffMemberships_AreNotInvigilated is the #480
// decision on this surface: the class owner and an assistant hold active
// memberships, but the invigilator is not among the invigilated. Exactly the
// apprenants get a row.
func TestGetGroupLiveProgress_StaffMemberships_AreNotInvigilated(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "invigilated-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "teacher-lp", groupModels.GroupMemberRoleOwner)
	addGroupMember(t, db, group.ID, "assistant-lp", groupModels.GroupMemberRoleManager)
	addGroupMember(t, db, group.ID, "student-a", groupModels.GroupMemberRoleMember)
	addGroupMember(t, db, group.ID, "student-b", groupModels.GroupMemberRoleMember)

	// The teacher is working in the class org too — presence must not conjure a row.
	createTerminalSession(t, db, "teacher-lp", terminalModels.StateRunning, &orgID, time.Now().Add(time.Hour))

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2, "the two apprenants, neither the owner nor the assistant")

	byUser := liveProgressByUserID(rows)
	assert.Contains(t, byUser, "student-a")
	assert.Contains(t, byUser, "student-b")
	assert.NotContains(t, byUser, "teacher-lp")
	assert.NotContains(t, byUser, "assistant-lp")
}

// TestGetGroupLiveProgress_StaffOnlyClass_ReturnsEmptySlice pins the zero-learner
// class (#480): a class carrying only its teaching staff has nobody to
// invigilate, and that answer marshals to [] rather than null.
func TestGetGroupLiveProgress_StaffOnlyClass_ReturnsEmptySlice(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "no-apprenant-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "teacher-lp", groupModels.GroupMemberRoleOwner)
	addGroupMember(t, db, group.ID, "assistant-lp", groupModels.GroupMemberRoleManager)

	scenario := seedScenarioWithSteps(t, db, "staff-only-scenario", "Only step")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	assert.NotNil(t, rows, "must be an empty slice, not nil")
	assert.Empty(t, rows)
}

// TestGetGroupLiveProgress_EmptyGroup_ReturnsEmptySlice pins the zero-input case:
// a class with no member marshals to [], never null, so the frontend can render
// it without a nil guard.
func TestGetGroupLiveProgress_EmptyGroup_ReturnsEmptySlice(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "empty-class", "teacher-lp", &orgID)

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	assert.NotNil(t, rows, "must be an empty slice, not nil")
	assert.Empty(t, rows)
}

// TestGetGroupLiveProgress_UnknownGroup_ReturnsEmptySlice pins the other
// zero-input edge: a well-formed id for a group that does not exist yields an
// empty listing rather than an error or a panic.
func TestGetGroupLiveProgress_UnknownGroup_ReturnsEmptySlice(t *testing.T) {
	db := freshTestDB(t)

	svc := services.NewTeacherDashboardService(db, nil, nil)
	rows, err := svc.GetGroupLiveProgress(uuid.New())
	require.NoError(t, err)
	assert.NotNil(t, rows)
	assert.Empty(t, rows)
}

// --- HTTP / authorization tests --------------------------------------------

// TestGetGroupLiveProgressAPI_Manager_Returns200 verifies the route is reachable
// by a group manager and serialises as a JSON array.
func TestGetGroupLiveProgressAPI_Manager_Returns200(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "api-class", "other-teacher", &orgID)
	addGroupMember(t, db, group.ID, "teacher-manager", groupModels.GroupMemberRoleManager)
	addGroupMember(t, db, group.ID, "student-api", groupModels.GroupMemberRoleMember)

	router := setupRealTeacherRouter(t, db, "teacher-manager", []string{"member"})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/teacher/groups/"+group.ID.String()+"/live-progress", nil)
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var rows []services.LearnerLiveProgress
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
	// Was 2 before #480, when the calling manager's own membership produced a row.
	require.Len(t, rows, 1, "the apprenant only — the manager reading the page is not invigilated")

	byUser := liveProgressByUserID(rows)
	require.Contains(t, byUser, "student-api")
	assert.NotContains(t, byUser, "teacher-manager")
	assert.NotNil(t, byUser["student-api"].Assignments, "assignments marshal as [], never null")
}

// TestGetGroupLiveProgressAPI_PlainMember_Returns403 — a learner must not read
// their classmates' positions. Layer 2 GroupRole(manager) is the gate.
func TestGetGroupLiveProgressAPI_PlainMember_Returns403(t *testing.T) {
	db := freshTestDB(t)
	group := createClassGroup(t, db, "denied-class", "other-teacher", nil)
	addGroupMember(t, db, group.ID, "student-nosy", groupModels.GroupMemberRoleMember)

	router := setupRealTeacherRouter(t, db, "student-nosy", []string{"member"})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/teacher/groups/"+group.ID.String()+"/live-progress", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestGetGroupLiveProgressAPI_NonMember_Returns403 — no tie to the class at all.
func TestGetGroupLiveProgressAPI_NonMember_Returns403(t *testing.T) {
	db := freshTestDB(t)
	group := createClassGroup(t, db, "stranger-class", "other-teacher", nil)

	router := setupRealTeacherRouter(t, db, "random-stranger", []string{"member"})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/teacher/groups/"+group.ID.String()+"/live-progress", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestGetGroupLiveProgressAPI_GarbageGroupID_Returns4xx — an unparseable id is a
// client error, never a 500.
func TestGetGroupLiveProgressAPI_GarbageGroupID_Returns4xx(t *testing.T) {
	db := freshTestDB(t)
	router := setupRealTeacherRouter(t, db, "platform-admin", []string{"admin"})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/teacher/groups/not-a-uuid/live-progress", nil)
	router.ServeHTTP(w, req)

	assert.GreaterOrEqual(t, w.Code, 400)
	assert.Less(t, w.Code, 500, "a malformed path parameter must not surface as a server error")
}

// --- "Mes classes" idle summary --------------------------------------------

// TestGetManagedGroupsOverview_ConnectedButStaleLearner_CountsAsIdle covers the
// console's "N inactifs" badge: a learner who is CONNECTED but whose last
// scenario activity is older than the threshold is the "stuck but not asking"
// signal the teacher needs. The threshold travels in the response so the label
// and the predicate can never drift apart.
func TestGetManagedGroupsOverview_ConnectedButStaleLearner_CountsAsIdle(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "idle-class", "teacher-idle", &orgID)
	addGroupMember(t, db, group.ID, "student-stale", groupModels.GroupMemberRoleMember)
	addGroupMember(t, db, group.ID, "student-busy", groupModels.GroupMemberRoleMember)
	// #480: the teacher sits in the same class, connected, and has not touched a
	// step in an hour. Both learner-facing figures must ignore them.
	addGroupMember(t, db, group.ID, "teacher-idle", groupModels.GroupMemberRoleOwner)

	scenario := seedScenarioWithSteps(t, db, "idle-scenario", "One", "Two")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	createTerminalSession(t, db, "student-stale", terminalModels.StateRunning, &orgID, time.Now().Add(time.Hour))
	createTerminalSession(t, db, "student-busy", terminalModels.StateRunning, &orgID, time.Now().Add(time.Hour))
	createTerminalSession(t, db, "teacher-idle", terminalModels.StateRunning, &orgID, time.Now().Add(time.Hour))

	stale := models.ScenarioSession{
		ScenarioID: scenario.ID, UserID: "student-stale", Status: "active",
		CurrentStep: 0, StartedAt: time.Now().Add(-2 * time.Hour),
	}
	require.NoError(t, db.Create(&stale).Error)
	busy := models.ScenarioSession{
		ScenarioID: scenario.ID, UserID: "student-busy", Status: "active",
		CurrentStep: 0, StartedAt: time.Now().Add(-2 * time.Hour),
	}
	require.NoError(t, db.Create(&busy).Error)
	teacherRun := models.ScenarioSession{
		ScenarioID: scenario.ID, UserID: "teacher-idle", Status: "active",
		CurrentStep: 0, StartedAt: time.Now().Add(-2 * time.Hour),
	}
	require.NoError(t, db.Create(&teacherRun).Error)

	// GORM stamps updated_at on write, so all rows start "just active"; age the
	// stale learner's and the teacher's activity past the threshold.
	seedStepProgress(t, db, stale.ID, 0, "active", 0, nil)
	seedStepProgress(t, db, busy.ID, 0, "active", 0, nil)
	seedStepProgress(t, db, teacherRun.ID, 0, "active", 0, nil)
	longAgo := time.Now().Add(-90 * time.Minute)
	require.NoError(t, db.Model(&models.ScenarioStepProgress{}).
		Where("session_id IN ?", []uuid.UUID{stale.ID, teacherRun.ID}).
		UpdateColumn("updated_at", longAgo).Error)

	svc := services.NewTeacherDashboardService(db, nil, nil)
	items, err := svc.GetManagedGroupsOverview("teacher-idle")
	require.NoError(t, err)
	require.Len(t, items, 1)

	summary := items[0]
	assert.Equal(t, 2, summary.LearnerCount, "the owner membership is staff")
	assert.Equal(t, 2, summary.LiveSessionCount, "the teacher's own terminal is not a learner connecting")
	assert.Equal(t, 1, summary.IdleMemberCount, "only the LEARNER with stale activity is idle")
	assert.Equal(t, int(services.LearnerIdleThreshold.Minutes()), summary.IdleThresholdMinutes,
		"the threshold travels with the count so the UI label cannot drift from the predicate")
}

// TestGetManagedGroupsOverview_DisconnectedLearner_NotCountedAsIdle keeps the two
// signals distinct: a learner with no live session is ABSENT, which the class
// view already shows as connected=false. Counting them as idle too would double
// report the same student under a label that means something else.
func TestGetManagedGroupsOverview_DisconnectedLearner_NotCountedAsIdle(t *testing.T) {
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "teacher-absent")
	group := createOwnedClassGroup(t, db, "absent-class", "teacher-absent", &orgID)
	addGroupMember(t, db, group.ID, "student-away", groupModels.GroupMemberRoleMember)

	scenario := seedScenarioWithSteps(t, db, "absent-scenario", "One")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	session := models.ScenarioSession{
		ScenarioID: scenario.ID, UserID: "student-away", Status: "active",
		CurrentStep: 0, StartedAt: time.Now().Add(-2 * time.Hour),
	}
	require.NoError(t, db.Create(&session).Error)
	seedStepProgress(t, db, session.ID, 0, "active", 0, nil)
	require.NoError(t, db.Model(&models.ScenarioStepProgress{}).
		Where("session_id = ?", session.ID).
		UpdateColumn("updated_at", time.Now().Add(-90*time.Minute)).Error)

	svc := services.NewTeacherDashboardService(db, nil, nil)
	items, err := svc.GetManagedGroupsOverview("teacher-absent")
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, 0, items[0].IdleMemberCount, "no live session means absent, not idle")
}

// TestGetMyGroupsAPI_NobodyIdle_SendsExplicitZeroIdleMemberCount pins the wire
// contract the console builds against (ocf-front !310): idle_member_count is
// OPTIONAL, and its absence means "not computed", never "nobody". A class where
// everyone is working must therefore serialise an explicit 0 — dropping the key
// would render as "unknown" and lose a real answer.
func TestGetMyGroupsAPI_NobodyIdle_SendsExplicitZeroIdleMemberCount(t *testing.T) {
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "teacher-wire")
	group := createOwnedClassGroup(t, db, "busy-class", "teacher-wire", &orgID)
	addGroupMember(t, db, group.ID, "student-working", groupModels.GroupMemberRoleMember)

	router := setupRealTeacherRouter(t, db, "teacher-wire", []string{"member"})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/teacher/groups", nil)
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var raw []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	require.Len(t, raw, 1)

	idle, present := raw[0]["idle_member_count"]
	require.True(t, present, "the key must be sent even when it is zero")
	assert.EqualValues(t, 0, idle)
	assert.EqualValues(t, int(services.LearnerIdleThreshold.Minutes()), raw[0]["idle_threshold_minutes"])
}

// TestGetGroupLiveProgress_FailedAttempts_CountTheOpenStepOnly: a teacher helps
// a learner stuck on the step they are on, so attempts on earlier steps do not
// count, and neither do those of a step the learner ended up passing.
func TestGetGroupLiveProgress_FailedAttempts_CountTheOpenStepOnly(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "attempts-class", "teacher-lp", &orgID)
	scenario := seedScenarioWithSteps(t, db, "attempts-scenario", "One", "Two")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	start := func(userID, currentStatus string) {
		addGroupMember(t, db, group.ID, userID, groupModels.GroupMemberRoleMember)
		session := models.ScenarioSession{
			ScenarioID: scenario.ID, UserID: userID, Status: "active", CurrentStep: 1, StartedAt: time.Now(),
		}
		require.NoError(t, db.Create(&session).Error)
		for order, step := range []struct {
			status   string
			attempts int
		}{{"completed", 5}, {currentStatus, 3}} {
			require.NoError(t, db.Create(&models.ScenarioStepProgress{
				SessionID: session.ID, StepOrder: order, Status: step.status, VerifyAttempts: step.attempts,
			}).Error)
		}
	}
	start("student-stuck", "active")
	start("student-passed", "completed")

	rows, err := services.NewTeacherDashboardService(db, nil, nil).GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	byUser := liveProgressByUserID(rows)
	assert.Equal(t, 3, byUser["student-stuck"].Assignments[0].FailedAttempts)
	assert.Equal(t, 0, byUser["student-passed"].Assignments[0].FailedAttempts)
}

// seedLiveRun puts a learner of the class on step 0 of a lab, on a machine of
// their own that is running, and returns the machine's session id.
func seedLiveRun(t *testing.T, db *gorm.DB, orgID uuid.UUID, scenarioID uuid.UUID, userID string, step models.ScenarioStepProgress) string {
	t.Helper()
	machine := terminalModels.Terminal{
		SessionID: uuid.NewString(), UserID: userID, State: terminalModels.StateRunning,
		OrganizationID: &orgID, ExpiresAt: time.Now().Add(time.Hour),
	}
	require.NoError(t, db.Create(&machine).Error)
	run := models.ScenarioSession{
		ScenarioID: scenarioID, UserID: userID, Status: "active", StartedAt: time.Now(), TerminalSessionID: &machine.SessionID,
	}
	require.NoError(t, db.Create(&run).Error)
	step.SessionID = run.ID
	if step.Status == "" {
		step.Status = "active"
	}
	require.NoError(t, db.Create(&step).Error)
	return machine.SessionID
}

// TestGetGroupLiveProgress_LiveMachine_IsGivenOnItsOwnLab: a learner with two
// labs open is on the one whose machine runs. A run whose machine is gone is
// open, but the learner is not on it.
func TestGetGroupLiveProgress_LiveMachine_IsGivenOnItsOwnLab(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "two-labs-class", "teacher-lp", &orgID)
	addGroupMember(t, db, group.ID, "student-two", groupModels.GroupMemberRoleMember)
	left := seedScenarioWithSteps(t, db, "lab-left", "One")
	current := seedScenarioWithSteps(t, db, "lab-current", "One")
	createScenarioAssignment(t, db, left.ID, &group.ID, nil, "group")
	createScenarioAssignment(t, db, current.ID, &group.ID, nil, "group")

	stopped := seedLiveRun(t, db, orgID, left.ID, "student-two", models.ScenarioStepProgress{})
	require.NoError(t, db.Model(&terminalModels.Terminal{}).Where("session_id = ?", stopped).Update("state", terminalModels.StateStopped).Error)
	running := seedLiveRun(t, db, orgID, current.ID, "student-two", models.ScenarioStepProgress{})

	rows, err := services.NewTeacherDashboardService(db, nil, nil).GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	machines := map[uuid.UUID]*string{}
	for _, lab := range rows[0].Assignments {
		machines[lab.ScenarioID] = lab.TerminalSessionID
	}
	assert.Nil(t, machines[left.ID])
	require.NotNil(t, machines[current.ID])
	assert.Equal(t, running, *machines[current.ID])
}

// TestGetGroupLiveProgress_NeedsHelp: whom the trainer goes to first. Stuck is
// failed checks on the step, or nothing done for a while; a learner who is
// getting on, waits at the gate or is not on the lab is not to be helped.
func TestGetGroupLiveProgress_NeedsHelp(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "help-class", "teacher-lp", &orgID)
	lab := seedScenarioWithSteps(t, db, "help-lab", "One", "Two")
	assignment := createScenarioAssignment(t, db, lab.ID, &group.ID, nil, "group")
	require.NoError(t, db.Model(&assignment).Update("step_gate", 1).Error)

	tries := services.LearnerStuckAttempts
	step := func(status string, attempts int) models.ScenarioStepProgress {
		return models.ScenarioStepProgress{Status: status, VerifyAttempts: attempts}
	}
	runs := map[string]models.ScenarioStepProgress{
		"getting-on": step("active", tries-1),
		"failing":    step("active", tries),
		"gone":       step("active", tries),
		"silent":     step("active", 0),
		"waiting":    step("completed", tries),
	}
	for userID, progress := range runs {
		addGroupMember(t, db, group.ID, userID, groupModels.GroupMemberRoleMember)
		seedLiveRun(t, db, orgID, lab.ID, userID, progress)
	}
	require.NoError(t, db.Model(&terminalModels.Terminal{}).Where("user_id = ?", "gone").Update("state", terminalModels.StateStopped).Error)
	longAgo := time.Now().Add(-2 * services.LearnerIdleThreshold)
	for _, userID := range []string{"silent", "waiting"} {
		require.NoError(t, db.Model(&models.ScenarioStepProgress{}).
			Where("session_id IN (?)", db.Model(&models.ScenarioSession{}).Select("id").Where("user_id = ?", userID)).
			UpdateColumn("updated_at", longAgo).Error)
	}

	rows, err := services.NewTeacherDashboardService(db, nil, nil).GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	needsHelp := map[string]bool{}
	for _, row := range rows {
		needsHelp[row.UserID] = row.Assignments[0].NeedsHelp
	}
	assert.Equal(t, map[string]bool{
		"getting-on": false, "failing": true, "gone": false, "silent": true, "waiting": false,
	}, needsHelp)
}

// TestGetGroupLiveProgress_PresentOnLab: a lab with a machine is followed while
// the machine runs. One without (a quiz) has none to look at: its learner is
// there as long as they answer.
func TestGetGroupLiveProgress_PresentOnLab(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "present-class", "teacher-lp", &orgID)
	lab := seedScenarioWithSteps(t, db, "present-lab", "One")
	createScenarioAssignment(t, db, lab.ID, &group.ID, nil, "group")

	for _, userID := range []string{"at-machine", "machine-off", "answering", "quiz-left", "quiz-done"} {
		addGroupMember(t, db, group.ID, userID, groupModels.GroupMemberRoleMember)
		seedLiveRun(t, db, orgID, lab.ID, userID, models.ScenarioStepProgress{})
	}
	require.NoError(t, db.Model(&terminalModels.Terminal{}).Where("user_id = ?", "machine-off").Update("state", terminalModels.StateStopped).Error)
	quizzes := db.Model(&models.ScenarioSession{}).Select("id").Where("user_id IN ?", []string{"answering", "quiz-left", "quiz-done"})
	require.NoError(t, db.Model(&models.ScenarioSession{}).Where("id IN (?)", quizzes).Update("terminal_session_id", nil).Error)
	require.NoError(t, db.Model(&models.ScenarioSession{}).Where("user_id = ?", "quiz-done").Update("status", "completed").Error)
	require.NoError(t, db.Model(&models.ScenarioStepProgress{}).
		Where("session_id IN (?)", db.Model(&models.ScenarioSession{}).Select("id").Where("user_id = ?", "quiz-left")).
		UpdateColumn("updated_at", time.Now().Add(-2*services.LearnerIdleThreshold)).Error)

	rows, err := services.NewTeacherDashboardService(db, nil, nil).GetGroupLiveProgress(group.ID)
	require.NoError(t, err)
	present := map[string]bool{}
	for _, row := range rows {
		present[row.UserID] = row.Assignments[0].Present
	}
	assert.Equal(t, map[string]bool{
		"at-machine": true, "machine-off": false, "answering": true, "quiz-left": false, "quiz-done": false,
	}, present)
}

// TestGetGroupLiveProgress_LabOutsideTheClass_IsNamed: the trainer sees the
// screen of any machine the learner runs in the organization, so
// the row must name its lab, assigned to the class or not.
func TestGetGroupLiveProgress_LabOutsideTheClass_IsNamed(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	group := createClassGroup(t, db, "free-work-class", "teacher-lp", &orgID)
	for _, userID := range []string{"public-lab", "free-machine", "nobody"} {
		addGroupMember(t, db, group.ID, userID, groupModels.GroupMemberRoleMember)
	}
	publicLab := seedScenarioWithSteps(t, db, "public-lab", "Only step")
	seedLiveRun(t, db, orgID, publicLab.ID, "public-lab", models.ScenarioStepProgress{Status: "active"})
	require.NoError(t, db.Create(&terminalModels.Terminal{
		SessionID: uuid.NewString(), UserID: "free-machine", State: terminalModels.StateRunning,
		OrganizationID: &orgID, ExpiresAt: time.Now().Add(time.Hour),
	}).Error)

	rows, err := services.NewTeacherDashboardService(db, nil, nil).GetGroupLiveProgress(group.ID)
	require.NoError(t, err)

	byUser := liveProgressByUserID(rows)
	require.NotNil(t, byUser["public-lab"].CurrentLab)
	assert.Equal(t, publicLab.ID, byUser["public-lab"].CurrentLab.ScenarioID)
	assert.Equal(t, publicLab.Title, byUser["public-lab"].CurrentLab.Title)
	assert.Empty(t, byUser["public-lab"].Assignments)
	assert.True(t, byUser["free-machine"].Connected)
	assert.Nil(t, byUser["free-machine"].CurrentLab, "a machine without a lab")
	assert.Nil(t, byUser["nobody"].CurrentLab)
}
