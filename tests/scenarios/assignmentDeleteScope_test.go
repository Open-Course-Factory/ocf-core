// tests/scenarios/assignmentDeleteScope_test.go
//
// Removing a class's assignment abandons (and releases the terminal of) only
// the runs that assignment gave: a plain learner's, the way
// ResetGroupScenarioSessions scopes a class reset. A class manager's or
// owner's run, a preview run, and the run of a learner who still reaches the
// scenario through another assignment are left alone.
package scenarios_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	access "soli/formations/src/auth/access"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

type assignmentDeleteOutcome struct {
	runs    map[string]uuid.UUID // by user
	deleted []string             // terminals deleted on tt-backend
}

// deleteClassAssignment seeds one class whose members each hold an open run
// on a terminal "term-<user>", deletes the class's assignment through the
// generic route, and reports what happened.
func deleteClassAssignment(t *testing.T) (*assignmentDeleteOutcome, func(user string) string) {
	t.Helper()
	srv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, srv.URL)
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "org-owner")
	addOrgMember(t, db, orgID, "org-manager", orgModels.OrgRoleManager)
	scenario := createTestScenarioForOrg(t, db, orgID, "assignment-scope")
	groupID := createTestGroupInOrg(t, db, orgID, "org-owner")
	members := map[string]groupModels.GroupMemberRole{
		"plain-learner":   groupModels.GroupMemberRoleMember,
		"class-manager":   groupModels.GroupMemberRoleManager,
		"class-owner":     groupModels.GroupMemberRoleOwner,
		"preview-learner": groupModels.GroupMemberRoleMember,
		"dual-learner":    groupModels.GroupMemberRoleMember,
	}
	for user, role := range members {
		addGroupMember(t, db, groupID, user, role)
	}
	assignment := createScenarioAssignment(t, db, scenario.ID, &groupID, &orgID, "group")

	// dual-learner is also in a second class the scenario stays assigned to.
	otherClass := createTestGroupInOrg(t, db, orgID, "org-owner")
	addGroupMember(t, db, otherClass, "dual-learner", groupModels.GroupMemberRoleMember)
	createScenarioAssignment(t, db, scenario.ID, &otherClass, &orgID, "group")

	out := &assignmentDeleteOutcome{runs: map[string]uuid.UUID{}}
	for user := range members {
		out.runs[user] = seedBulkRun(t, db, scenario.ID, user, "active", "term-"+user, true)
	}
	require.NoError(t, db.Model(&models.ScenarioSession{}).Where("id = ?", out.runs["preview-learner"]).
		Update("is_preview", true).Error)

	router := setupArchiveRouter(t, db, "org-manager", []string{"member"})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/scenario-assignments/"+assignment.ID.String(), nil))
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())

	// Control: the run only that assignment gave is abandoned and released.
	assert.Equal(t, "abandoned", sessionStatus(t, db, out.runs["plain-learner"]))
	assert.Equal(t, terminalModels.StateDeleted, terminalState(t, db, "term-plain-learner"))

	rec.mu.Lock()
	out.deleted = append([]string(nil), rec.deleted...)
	rec.mu.Unlock()
	return out, func(user string) string { return sessionStatus(t, db, out.runs[user]) }
}

func assertRunKept(t *testing.T, user string) {
	t.Helper()
	out, status := deleteClassAssignment(t)
	assert.Equal(t, "active", status(user), "%s's run must not be abandoned", user)
	assert.NotContains(t, out.deleted, "term-"+user, "%s's terminal must not be deleted", user)
}

func TestDeleteScenarioAssignment_KeepsClassManagerRun(t *testing.T) {
	assertRunKept(t, "class-manager")
}

func TestDeleteScenarioAssignment_KeepsClassOwnerRun(t *testing.T) {
	assertRunKept(t, "class-owner")
}

func TestDeleteScenarioAssignment_KeepsPreviewRun(t *testing.T) {
	assertRunKept(t, "preview-learner")
}

func TestDeleteScenarioAssignment_KeepsRunReachedThroughAnotherAssignment(t *testing.T) {
	assertRunKept(t, "dual-learner")
}

// --- what "still reaches the scenario" counts ------------------------------

func deleteAssignmentAs(t *testing.T, db *gorm.DB, userID string, roles []string, assignmentID uuid.UUID) {
	t.Helper()
	router := setupArchiveRouter(t, db, userID, roles)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/scenario-assignments/"+assignmentID.String(), nil))
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())
}

// twoClassLearner seeds a learner in two classes of one org that both assign
// the scenario, with an open run on their own terminal.
type twoClassLearner struct {
	db                       *gorm.DB
	rec                      *persistenceRecorder
	scenarioID               uuid.UUID
	classA, classB           uuid.UUID
	assignmentA, assignmentB uuid.UUID
	run                      uuid.UUID
}

func seedTwoClassLearner(t *testing.T) twoClassLearner {
	t.Helper()
	srv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, srv.URL)
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "org-owner")
	addOrgMember(t, db, orgID, "org-manager", orgModels.OrgRoleManager)
	scenario := createTestScenarioForOrg(t, db, orgID, "two-classes")
	f := twoClassLearner{db: db, rec: rec, scenarioID: scenario.ID}
	f.classA = createTestGroupInOrg(t, db, orgID, "org-owner")
	f.classB = createTestGroupInOrg(t, db, orgID, "org-owner")
	for _, class := range []uuid.UUID{f.classA, f.classB} {
		addGroupMember(t, db, class, "two-class-learner", groupModels.GroupMemberRoleMember)
	}
	f.assignmentA = createScenarioAssignment(t, db, scenario.ID, &f.classA, &orgID, "group").ID
	f.assignmentB = createScenarioAssignment(t, db, scenario.ID, &f.classB, &orgID, "group").ID
	f.run = seedBulkRun(t, db, scenario.ID, "two-class-learner", "active", "term-two-class", true)
	return f
}

func (f twoClassLearner) deleted() []string {
	f.rec.mu.Lock()
	defer f.rec.mu.Unlock()
	return append([]string(nil), f.rec.deleted...)
}

func TestDeleteScenarioAssignment_BothClassAssignmentsDeleted_SecondAbandons(t *testing.T) {
	f := seedTwoClassLearner(t)

	deleteAssignmentAs(t, f.db, "org-manager", []string{"member"}, f.assignmentA)
	assert.Equal(t, "active", sessionStatus(t, f.db, f.run), "class B still assigns the scenario")

	deleteAssignmentAs(t, f.db, "org-manager", []string{"member"}, f.assignmentB)
	assert.Equal(t, "abandoned", sessionStatus(t, f.db, f.run), "nothing assigns it any more")
	assert.Equal(t, []string{"term-two-class"}, f.deleted())
}

func TestDeleteScenarioAssignment_OtherAssignmentInactive_Abandons(t *testing.T) {
	f := seedTwoClassLearner(t)
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("id = ?", f.assignmentB).Update("is_active", false).Error)

	deleteAssignmentAs(t, f.db, "org-manager", []string{"member"}, f.assignmentA)

	assert.Equal(t, "abandoned", sessionStatus(t, f.db, f.run), "an inactive assignment reaches nobody")
	assert.Equal(t, []string{"term-two-class"}, f.deleted())
}

func TestDeleteScenarioAssignment_OtherClassArchived_Abandons(t *testing.T) {
	f := seedTwoClassLearner(t)
	require.NoError(t, f.db.Model(&groupModels.ClassGroup{}).Where("id = ?", f.classB).Update("archived_at", time.Now()).Error)

	deleteAssignmentAs(t, f.db, "org-manager", []string{"member"}, f.assignmentA)

	assert.Equal(t, "abandoned", sessionStatus(t, f.db, f.run), "an archived class's assignment reaches nobody")
	assert.Equal(t, []string{"term-two-class"}, f.deleted())
}

// --- organization-wide assignment ------------------------------------------

// Removing an organization-wide assignment cleans up like a class one: it
// abandons (and releases the terminal of) the non-preview runs of the
// organization's learners the scenario no longer reaches. "Learner" is the
// organization role member only, as groupModels.LearnerRoles is member only:
// teacher ranks at RoleMinimumForClassrooms, i.e. staff who run classes.
type orgWideOutcome struct {
	runs    map[string]uuid.UUID
	deleted []string
}

func deleteOrgWideAssignment(t *testing.T) (orgWideOutcome, func(user string) string) {
	t.Helper()
	srv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, srv.URL)
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "org-owner")
	members := map[string]orgModels.OrganizationMemberRole{
		"org-learner":         orgModels.OrgRoleMember,
		"org-preview-learner": orgModels.OrgRoleMember,
		"org-class-learner":   orgModels.OrgRoleMember,
		"org-teacher":         orgModels.OrganizationMemberRole(access.RoleTeacher),
		"org-manager":         orgModels.OrgRoleManager,
		"org-owner":           orgModels.OrgRoleOwner,
	}
	for user, role := range members {
		addOrgMember(t, db, orgID, user, role)
	}
	scenario := createTestScenarioForOrg(t, db, orgID, "org-wide")
	assignment := createScenarioAssignment(t, db, scenario.ID, nil, &orgID, "org")

	// org-class-learner also has the scenario through a class of the org.
	class := createTestGroupInOrg(t, db, orgID, "org-owner")
	addGroupMember(t, db, class, "org-class-learner", groupModels.GroupMemberRoleMember)
	createScenarioAssignment(t, db, scenario.ID, &class, &orgID, "group")

	// A member of another organization only, with a run on the same scenario.
	otherOrg := createTestOrg(t, db, "other-owner")
	addOrgMember(t, db, otherOrg, "other-org-learner", orgModels.OrgRoleMember)

	out := orgWideOutcome{runs: map[string]uuid.UUID{}}
	for _, user := range append(slices.Collect(maps.Keys(members)), "other-org-learner") {
		out.runs[user] = seedBulkRun(t, db, scenario.ID, user, "active", "term-"+user, true)
	}
	require.NoError(t, db.Model(&models.ScenarioSession{}).Where("id = ?", out.runs["org-preview-learner"]).
		Update("is_preview", true).Error)

	deleteAssignmentAs(t, db, "org-manager", []string{"member"}, assignment.ID)

	rec.mu.Lock()
	out.deleted = append([]string(nil), rec.deleted...)
	rec.mu.Unlock()
	return out, func(user string) string { return sessionStatus(t, db, out.runs[user]) }
}

func TestDeleteScenarioAssignment_OrgWide_AbandonsLearnerRunAndReleasesTerminal(t *testing.T) {
	out, status := deleteOrgWideAssignment(t)
	assert.Equal(t, "abandoned", status("org-learner"),
		"a plain organization learner the scenario no longer reaches loses the run")
	assert.Equal(t, []string{"term-org-learner"}, out.deleted,
		"only that learner's terminal is released")
}

func assertOrgWideRunKept(t *testing.T, user string) {
	t.Helper()
	out, status := deleteOrgWideAssignment(t)
	assert.Equal(t, "active", status(user), "%s's run must not be abandoned", user)
	assert.NotContains(t, out.deleted, "term-"+user, "%s's terminal must not be deleted", user)
}

func TestDeleteScenarioAssignment_OrgWide_KeepsManagerRun(t *testing.T) {
	assertOrgWideRunKept(t, "org-manager")
}

func TestDeleteScenarioAssignment_OrgWide_KeepsOwnerRun(t *testing.T) {
	assertOrgWideRunKept(t, "org-owner")
}

func TestDeleteScenarioAssignment_OrgWide_KeepsTeacherRun(t *testing.T) {
	assertOrgWideRunKept(t, "org-teacher")
}

func TestDeleteScenarioAssignment_OrgWide_KeepsPreviewRun(t *testing.T) {
	assertOrgWideRunKept(t, "org-preview-learner")
}

func TestDeleteScenarioAssignment_OrgWide_KeepsRunReachedThroughClassAssignment(t *testing.T) {
	assertOrgWideRunKept(t, "org-class-learner")
}

func TestDeleteScenarioAssignment_OrgWide_LeavesOtherOrganizationUntouched(t *testing.T) {
	assertOrgWideRunKept(t, "other-org-learner")
}

// Pins the choice made with the fix: a scenario of the public catalogue
// reaches every learner, so removing a class's assignment keeps their runs.
func TestDeleteScenarioAssignment_PublicScenario_KeepsRuns(t *testing.T) {
	srv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, srv.URL)
	db := freshTestDB(t)
	scenario := models.Scenario{Name: "public-assigned", Title: "Public Assigned", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "xs"}), CreatedByID: "author", IsPublic: true}
	require.NoError(t, db.Create(&scenario).Error)
	class := createClassGroup(t, db, "public-class", "trainer", nil).ID
	addGroupMember(t, db, class, "public-learner", groupModels.GroupMemberRoleMember)
	assignment := createScenarioAssignment(t, db, scenario.ID, &class, nil, "group")
	run := seedBulkRun(t, db, scenario.ID, "public-learner", "active", "term-public-learner", true)

	deleteAssignmentAs(t, db, "platform-admin", []string{"administrator"}, assignment.ID)

	assert.Equal(t, "active", sessionStatus(t, db, run))
	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Empty(t, rec.deleted)
}

// --- scope versus ids -------------------------------------------------------

// scopeFixture: an org scenario, a class of that org with one learner, and an
// organization learner outside the class, each with an open run.
type scopeFixture struct {
	db                          *gorm.DB
	rec                         *persistenceRecorder
	orgID, classID, scenarioID  uuid.UUID
	classLearnerRun, orgOnlyRun uuid.UUID
}

func seedScopeFixture(t *testing.T) scopeFixture {
	t.Helper()
	srv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, srv.URL)
	db := freshTestDB(t)
	f := scopeFixture{db: db, rec: rec}
	f.orgID = createTestOrg(t, db, "org-owner")
	addOrgMember(t, db, f.orgID, "org-manager", orgModels.OrgRoleManager)
	addOrgMember(t, db, f.orgID, "scope-class-learner", orgModels.OrgRoleMember)
	addOrgMember(t, db, f.orgID, "scope-org-learner", orgModels.OrgRoleMember)
	f.scenarioID = createTestScenarioForOrg(t, db, f.orgID, "scope-vs-ids").ID
	f.classID = createTestGroupInOrg(t, db, f.orgID, "org-owner")
	addGroupMember(t, db, f.classID, "scope-class-learner", groupModels.GroupMemberRoleMember)
	f.classLearnerRun = seedBulkRun(t, db, f.scenarioID, "scope-class-learner", "active", "term-scope-class-learner", true)
	f.orgOnlyRun = seedBulkRun(t, db, f.scenarioID, "scope-org-learner", "active", "term-scope-org-learner", true)
	return f
}

func (f scopeFixture) deleted() []string {
	f.rec.mu.Lock()
	defer f.rec.mu.Unlock()
	return append([]string(nil), f.rec.deleted...)
}

// Access reads the scope column: an `org` row that also names a class grants
// the whole organization, so its removal must clean up the organization.
func TestDeleteScenarioAssignment_OrgScopeNamingAClass_CleansUpTheOrganization(t *testing.T) {
	f := seedScopeFixture(t)
	assignment := createScenarioAssignment(t, f.db, f.scenarioID, &f.classID, &f.orgID, "org")
	reached, err := services.CheckScenarioAccess(f.db, "scope-org-learner", f.scenarioID)
	require.NoError(t, err)
	require.True(t, reached, "precondition: the org-scope row reaches a learner outside the class")

	deleteAssignmentAs(t, f.db, "org-manager", []string{"member"}, assignment.ID)

	assert.Equal(t, "abandoned", sessionStatus(t, f.db, f.orgOnlyRun),
		"the organization learner this row gave the scenario to loses the run")
	assert.Contains(t, f.deleted(), "term-scope-org-learner")
}

// Guard: a class assignment carries its organization id too, and still cleans
// up the class only.
func TestDeleteScenarioAssignment_GroupScopeWithOrgID_CleansUpTheClassOnly(t *testing.T) {
	f := seedScopeFixture(t)
	assignment := createScenarioAssignment(t, f.db, f.scenarioID, &f.classID, &f.orgID, "group")

	deleteAssignmentAs(t, f.db, "org-manager", []string{"member"}, assignment.ID)

	assert.Equal(t, "abandoned", sessionStatus(t, f.db, f.classLearnerRun), "control: the class learner's run goes")
	assert.Equal(t, "active", sessionStatus(t, f.db, f.orgOnlyRun), "an organization learner outside the class keeps the run")
	assert.Equal(t, []string{"term-scope-class-learner"}, f.deleted())
}

// Pins current behaviour: a class MANAGER whose organization role is plain
// member counts as an organization learner, so removing an organization-wide
// assignment abandons their run (no class assignment reaches them).
func TestDeleteScenarioAssignment_OrgWide_ClassManagerWithOrgMemberRole_RunAbandoned(t *testing.T) {
	f := seedScopeFixture(t)
	addOrgMember(t, f.db, f.orgID, "scope-class-manager", orgModels.OrgRoleMember)
	addGroupMember(t, f.db, f.classID, "scope-class-manager", groupModels.GroupMemberRoleManager)
	run := seedBulkRun(t, f.db, f.scenarioID, "scope-class-manager", "active", "term-scope-class-manager", true)
	assignment := createScenarioAssignment(t, f.db, f.scenarioID, nil, &f.orgID, "org")

	deleteAssignmentAs(t, f.db, "org-manager", []string{"member"}, assignment.ID)

	assert.Equal(t, "abandoned", sessionStatus(t, f.db, run))
	assert.Contains(t, f.deleted(), "term-scope-class-manager")
}

// The create route stores an assignment only when its scope and its ids say
// the same thing: access grants from the scope column alone.
func TestCreateScenarioAssignment_ScopeMustAgreeWithIDs(t *testing.T) {
	cases := []struct {
		name     string
		body     func(f scopeFixture) map[string]any
		wantCode int
	}{
		{"org scope naming a class", func(f scopeFixture) map[string]any {
			return map[string]any{"scope": "org", "group_id": f.classID, "organization_id": f.orgID}
		}, http.StatusBadRequest},
		{"group scope without a class", func(f scopeFixture) map[string]any {
			return map[string]any{"scope": "group", "organization_id": f.orgID}
		}, http.StatusBadRequest},
		{"org scope without an organization", func(f scopeFixture) map[string]any {
			return map[string]any{"scope": "org", "group_id": f.classID}
		}, http.StatusBadRequest},
		{"unknown scope", func(f scopeFixture) map[string]any {
			return map[string]any{"scope": "everyone", "group_id": f.classID, "organization_id": f.orgID}
		}, http.StatusBadRequest},
		// Controls: what ocf-front sends for a class, a class naming its
		// organization, and an organization-wide assignment.
		{"control: group scope with its class", func(f scopeFixture) map[string]any {
			return map[string]any{"scope": "group", "group_id": f.classID}
		}, http.StatusCreated},
		{"control: group scope with its class and organization", func(f scopeFixture) map[string]any {
			return map[string]any{"scope": "group", "group_id": f.classID, "organization_id": f.orgID}
		}, http.StatusCreated},
		{"control: org scope with its organization", func(f scopeFixture) map[string]any {
			return map[string]any{"scope": "org", "organization_id": f.orgID}
		}, http.StatusCreated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := seedScopeFixture(t)
			body := tc.body(f)
			body["scenario_id"] = f.scenarioID
			raw, err := json.Marshal(body)
			require.NoError(t, err)
			router := setupArchiveRouter(t, f.db, "org-manager", []string{"member"})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/scenario-assignments", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)
			var stored int64
			require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("scenario_id = ?", f.scenarioID).Count(&stored).Error)

			assert.Equal(t, tc.wantCode, w.Code, "body: %s", w.Body.String())
			if tc.wantCode == http.StatusCreated {
				assert.Equal(t, int64(1), stored)
			} else {
				assert.Zero(t, stored, "nothing is stored")
			}
		})
	}
}
