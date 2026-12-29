package scenarios_test

// Learning paths in classes (#713, slice 3): a class's trainer assigns a path,
// which assigns each of its labs, sets the path's dates on all of them at
// once, and takes the path off the class.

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
	"gorm.io/gorm"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/mocks"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	"soli/formations/src/scenarios/services"
)

// classPathRouter mounts the class path routes as production does, behind
// Layer 2, with the live scenario hooks and the assignment entity.
func classPathRouter(t *testing.T, db *gorm.DB, userID string) *gin.Engine {
	t.Helper()
	access.RouteRegistry.Reset()
	access.ResetEnforcers()
	mockEnforcer := mocks.NewMockEnforcer()
	mockEnforcer.EnforceFunc = func(params ...any) (bool, error) { return true, nil }
	mockEnforcer.AddPolicyFunc = func(params ...any) (bool, error) { return true, nil }
	mockEnforcer.LoadPolicyFunc = func() error { return nil }
	originalEnforcer := casdoor.Enforcer
	casdoor.Enforcer = mockEnforcer
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	originalDB := sqldb.DB
	sqldb.DB = db
	scenarioController.RegisterScenarioPermissions(mockEnforcer)
	scenarioRegistration.RegisterScenarioAssignment(ems.GlobalEntityRegistrationService)
	scenarioRegistration.RegisterLearningPath(ems.GlobalEntityRegistrationService)
	access.RegisterBuiltinEnforcers(nil, access.NewGormMembershipChecker(db))
	hooks.GlobalHookRegistry.ClearAllHooks()
	hooks.GlobalHookRegistry.DisableAllHooks(false)
	scenarioHooks.InitScenarioHooks(db)
	t.Cleanup(func() {
		hooks.GlobalHookRegistry.ClearAllHooks()
		ems.GlobalEntityRegistrationService = originalSvc
		casdoor.Enforcer = originalEnforcer
		sqldb.DB = originalDB
		access.RouteRegistry.Reset()
		access.ResetEnforcers()
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) { c.Set("userId", userID); c.Set("userRoles", asMember); c.Next() })
	api.Use(access.Layer2Enforcement())
	ctrl := scenarioController.NewTeacherController(db)
	api.POST("/teacher/groups/:groupId/learning-paths", ctrl.AssignLearningPath)
	api.PATCH("/teacher/groups/:groupId/learning-paths/:pathId", ctrl.SetLearningPathDates)
	api.DELETE("/teacher/groups/:groupId/learning-paths/:pathId", ctrl.DetachLearningPath)
	api.PATCH("/scenario-assignments/:id", entityManagementController.NewGenericController(db, nil).EditEntity)
	api.GET("/scenario-assignments", entityManagementController.NewGenericController(db, nil).GetEntities)
	api.POST("/scenario-assignments", entityManagementController.NewGenericController(db, nil).AddEntity)
	return r
}

type classPathFixture struct {
	schoolFixture
	class       uuid.UUID
	first, last models.Scenario
	path        models.LearningPath
}

// newClassPathFixture is the school of newSchoolFixture with a class its
// teacher manages, a learner in it, and a path of two school labs.
func newClassPathFixture(t *testing.T) classPathFixture {
	t.Helper()
	f := classPathFixture{schoolFixture: newSchoolFixture(t)}
	f.class = createTestGroupInOrg(t, f.db, f.school, "school-teacher")
	addGroupMember(t, f.db, f.class, "school-teacher", "manager")
	addGroupMember(t, f.db, f.class, "school-learner", "member")
	f.first = f.lab
	f.last = *createTestScenarioForOrg(t, f.db, f.school, "school-lab-two")
	f.path = seedLearningPath(t, f.db, models.LearningPath{Title: "Networking", OrganizationID: &f.school,
		CreatedByID: "school-teacher", ScenarioIDs: []uuid.UUID{f.first.ID, f.last.ID}})
	return f
}

func (f classPathFixture) classAssignments(t *testing.T) map[uuid.UUID]models.ScenarioAssignment {
	t.Helper()
	var assignments []models.ScenarioAssignment
	require.NoError(t, f.db.Where("group_id = ?", f.class).Find(&assignments).Error)
	byLab := map[uuid.UUID]models.ScenarioAssignment{}
	for _, a := range assignments {
		byLab[a.ScenarioID] = a
	}
	return byLab
}

// Assigning a path assigns each of its labs with the path's dates; a lab the
// class already had keeps its one assignment, which now belongs to the path.
func TestClassPath_AssigningAPathAssignsEachLab(t *testing.T) {
	f := newClassPathFixture(t)
	already := createScenarioAssignment(t, f.db, f.first.ID, &f.class, nil, "group")
	start, deadline := time.Now().Add(time.Hour).Truncate(time.Second), time.Now().Add(48*time.Hour).Truncate(time.Second)
	r := classPathRouter(t, f.db, "school-teacher")

	w := callTemplates(t, r, http.MethodPost, "/teacher/groups/"+f.class.String()+"/learning-paths",
		map[string]any{"learning_path_id": f.path.ID, "start_date": start, "deadline": deadline})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assignments := f.classAssignments(t)
	require.Len(t, assignments, 2, "one assignment per lab")
	assert.Equal(t, already.ID, assignments[f.first.ID].ID, "the lab already assigned keeps its assignment")
	for _, lab := range []models.Scenario{f.first, f.last} {
		a := assignments[lab.ID]
		require.NotNil(t, a.LearningPathID, lab.Title)
		assert.Equal(t, f.path.ID, *a.LearningPathID)
		assert.True(t, a.IsActive)
		require.NotNil(t, a.StartDate)
		assert.True(t, start.Equal(*a.StartDate), lab.Title)
		require.NotNil(t, a.Deadline)
		assert.True(t, deadline.Equal(*a.Deadline), lab.Title)
	}
}

func (f classPathFixture) assignPath(t *testing.T, r *gin.Engine, pathID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	return callTemplates(t, r, http.MethodPost, "/teacher/groups/"+f.class.String()+"/learning-paths", map[string]any{"learning_path_id": pathID})
}

// A lab sits in one path of a class: a second path holding it is refused,
// naming the lab and the path that has it, and the class is left as it was.
func TestClassPath_ALabAlreadyInAnotherPathOfTheClassRefused(t *testing.T) {
	f := newClassPathFixture(t)
	other := seedLearningPath(t, f.db, models.LearningPath{Title: "Security", OrganizationID: &f.school,
		CreatedByID: "school-teacher", ScenarioIDs: []uuid.UUID{f.last.ID}})
	r := classPathRouter(t, f.db, "school-teacher")
	require.Equal(t, http.StatusNoContent, f.assignPath(t, r, f.path.ID).Code)

	w := f.assignPath(t, r, other.ID)

	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	details := entityErrorDetails(t, w.Body.Bytes())
	assert.Equal(t, "lab_in_other_path", details["reason"])
	assert.Equal(t, f.last.Title, details["scenario_title"])
	assert.Equal(t, "Networking", details["learning_path_title"])
	assert.Contains(t, w.Body.String(), "is already in the path", "the English sentence stays")
	assert.Equal(t, f.path.ID, *f.classAssignments(t)[f.last.ID].LearningPathID)
}

func (f classPathFixture) pathURL() string {
	return "/teacher/groups/" + f.class.String() + "/learning-paths/" + f.path.ID.String()
}

// The path's dates are set once for the class, on every lab of the path; a
// lab of the class outside the path keeps its own. A path the class does not
// have is not found.
func TestClassPath_SettingThePathsDatesSetsThemOnEveryLab(t *testing.T) {
	f := newClassPathFixture(t)
	single := createTestScenarioForOrg(t, f.db, f.school, "single-lab")
	createScenarioAssignment(t, f.db, single.ID, &f.class, nil, "group")
	r := classPathRouter(t, f.db, "school-teacher")
	require.Equal(t, http.StatusNoContent, f.assignPath(t, r, f.path.ID).Code)
	deadline := time.Now().Add(72 * time.Hour).Truncate(time.Second)

	w := callTemplates(t, r, http.MethodPatch, f.pathURL(), map[string]any{"start_date": nil, "deadline": deadline})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assignments := f.classAssignments(t)
	for _, lab := range []models.Scenario{f.first, f.last} {
		assert.Nil(t, assignments[lab.ID].StartDate)
		require.NotNil(t, assignments[lab.ID].Deadline, lab.Title)
		assert.True(t, deadline.Equal(*assignments[lab.ID].Deadline))
	}
	assert.Nil(t, assignments[single.ID].Deadline, "a lab outside the path keeps its dates")

	unknown := "/teacher/groups/" + f.class.String() + "/learning-paths/" + uuid.NewString()
	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodPatch, unknown, map[string]any{"deadline": deadline}).Code)
}

// Taking a path off a class keeps its labs assigned, each on its own now: no
// path, and no course name the startup migration could turn back into one.
func TestClassPath_TakingThePathOffKeepsItsLabsOnTheirOwn(t *testing.T) {
	f := newClassPathFixture(t)
	r := classPathRouter(t, f.db, "school-teacher")
	require.Equal(t, http.StatusNoContent, f.assignPath(t, r, f.path.ID).Code)
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("group_id = ?", f.class).Update("course_name", "Networking").Error)

	w := callTemplates(t, r, http.MethodDelete, f.pathURL(), nil)

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assignments := f.classAssignments(t)
	require.Len(t, assignments, 2)
	for _, a := range assignments {
		assert.True(t, a.IsActive)
		assert.Nil(t, a.LearningPathID)
		assert.Empty(t, a.CourseName)
	}
	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodDelete, f.pathURL(), nil).Code)
}

// A lab in a path takes the path's dates: its own date edit is refused, with
// the way to set them. Its other fields, and a lab on its own, edit as before.
func TestClassPath_ALabInAPathRefusesItsOwnDateEdit(t *testing.T) {
	f := newClassPathFixture(t)
	single := createTestScenarioForOrg(t, f.db, f.school, "single-lab")
	alone := createScenarioAssignment(t, f.db, single.ID, &f.class, nil, "group")
	r := classPathRouter(t, f.db, "school-teacher")
	require.Equal(t, http.StatusNoContent, f.assignPath(t, r, f.path.ID).Code)
	inPath := f.classAssignments(t)[f.first.ID]
	deadline := time.Now().Add(72 * time.Hour)

	w := callTemplates(t, r, http.MethodPatch, "/scenario-assignments/"+inPath.ID.String(), map[string]any{"deadline": deadline})
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	details := entityErrorDetails(t, w.Body.Bytes())
	assert.Equal(t, "date_set_by_path", details["reason"])
	assert.Contains(t, w.Body.String(), "learning path", "the English sentence stays")
	w = callTemplates(t, r, http.MethodPatch, "/scenario-assignments/"+inPath.ID.String(), map[string]any{"is_active": false})
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = callTemplates(t, r, http.MethodPatch, "/scenario-assignments/"+alone.ID.String(), map[string]any{"deadline": deadline})
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

// A path lists the classes that run it, so its edit form can tell a trainer
// whose session an edit changes; and it is not deleted while one runs it.
func TestClassPath_APathListsItsClassesAndIsNotDeletedWhileInUse(t *testing.T) {
	f := newClassPathFixture(t)
	second := createTestGroupInOrg(t, f.db, f.school, "school-teacher")
	require.NoError(t, f.db.Model(&groupModels.ClassGroup{}).Where("id = ?", second).Updates(map[string]any{"display_name": "Archived class"}).Error)
	for _, class := range []uuid.UUID{f.class, second} {
		for _, lab := range []models.Scenario{f.first, f.last} {
			a := createScenarioAssignment(t, f.db, lab.ID, &class, nil, "group")
			require.NoError(t, f.db.Model(a).Update("learning_path_id", f.path.ID).Error)
		}
	}
	r := learningPathRouter(t, f.db, "school-teacher", asMember)

	w := callTemplates(t, r, http.MethodGet, "/learning-paths/"+f.path.ID.String(), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.ElementsMatch(t, []uuid.UUID{f.class, second}, classIDsOf(t, w.Body.Bytes()))

	require.NoError(t, f.db.Model(&groupModels.ClassGroup{}).Where("id = ?", second).Update("archived_at", time.Now()).Error)
	w = callTemplates(t, r, http.MethodDelete, "/learning-paths/"+f.path.ID.String(), nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	details := entityErrorDetails(t, w.Body.Bytes())
	assert.Equal(t, "path_in_use", details["reason"])
	assert.ElementsMatch(t, []any{"Test Group", "Archived class"}, details["classes"], "an archived class's history keeps its path")
	assert.EqualValues(t, 1, details["archived_count"])
	assert.Contains(t, w.Body.String(), "2 class(es) run this learning path, 1 of them archived")

	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("learning_path_id = ?", f.path.ID).Update("learning_path_id", nil).Error)
	assert.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, "/learning-paths/"+f.path.ID.String(), nil).Code)
}

// Editing a path reaches every class that runs it, from the next launch on: a
// lab taken off the path is switched off in each class, its results kept; a
// lab added is assigned with the path's dates there.
func TestClassPath_EditingThePathReachesItsClasses(t *testing.T) {
	f := newClassPathFixture(t)
	start, deadline := time.Now().Add(time.Hour).Truncate(time.Second), time.Now().Add(48*time.Hour).Truncate(time.Second)
	require.Equal(t, http.StatusNoContent, callTemplates(t, classPathRouter(t, f.db, "school-teacher"), http.MethodPost,
		"/teacher/groups/"+f.class.String()+"/learning-paths",
		map[string]any{"learning_path_id": f.path.ID, "start_date": start, "deadline": deadline}).Code)
	third := createTestScenarioForOrg(t, f.db, f.school, "school-lab-three")

	w := callTemplates(t, learningPathRouter(t, f.db, "school-teacher", asMember), http.MethodPatch,
		"/learning-paths/"+f.path.ID.String(), map[string]any{"scenario_ids": []uuid.UUID{f.first.ID, third.ID}})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assignments := f.classAssignments(t)
	require.Len(t, assignments, 3)
	assert.True(t, assignments[f.first.ID].IsActive)
	assert.False(t, assignments[f.last.ID].IsActive, "the lab taken off the path is switched off, never deleted")
	added := assignments[third.ID]
	assert.True(t, added.IsActive)
	require.NotNil(t, added.LearningPathID)
	assert.Equal(t, f.path.ID, *added.LearningPathID)
	require.NotNil(t, added.StartDate)
	assert.True(t, start.Equal(*added.StartDate))
	require.NotNil(t, added.Deadline)
	assert.True(t, deadline.Equal(*added.Deadline))

	require.NoError(t, f.db.Model(&added).Update("is_active", false).Error)
	w = callTemplates(t, learningPathRouter(t, f.db, "school-teacher", asMember), http.MethodPatch,
		"/learning-paths/"+f.path.ID.String(), map[string]any{"title": "Renamed"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.False(t, f.classAssignments(t)[third.ID].IsActive, "a lab of the path its trainer switched off stays off")
	assert.Len(t, f.classAssignments(t), 3)
}

// The class's pages and the learner's card say which path each lab belongs
// to, its title, the lab's place in it and how many labs it has; a lab on its
// own says none.
func TestClassPath_ReadModelsPlaceEachLabInItsPath(t *testing.T) {
	f := newClassPathFixture(t)
	single := createTestScenarioForOrg(t, f.db, f.school, "single-lab")
	createScenarioAssignment(t, f.db, single.ID, &f.class, nil, "group")
	putPathOnClass(t, f.db, f.class, f.path)

	rows, err := services.NewTeacherDashboardService(f.db, nil, nil).GetGroupLiveProgress(f.class)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	byLab := map[uuid.UUID]services.LearnerAssignmentProgress{}
	for _, a := range rows[0].Assignments {
		byLab[a.ScenarioID] = a
	}
	last := byLab[f.last.ID]
	require.NotNil(t, last.PathPlace, "live progress places the lab")
	assert.Equal(t, dto.PathPlace{LearningPathID: f.path.ID, LearningPathTitle: "Networking", Position: 2, LabCount: 2}, *last.PathPlace)
	assert.Nil(t, byLab[single.ID].PathPlace)

	registry := ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterScenarioAssignment(registry)
	ops, found := registry.GetEntityOps("ScenarioAssignment")
	require.True(t, found)
	assigned := f.classAssignments(t)[f.last.ID]
	converted, err := ops.ConvertModelToDto(&assigned)
	require.NoError(t, err)
	out := converted.(dto.ScenarioAssignmentOutput)
	require.NotNil(t, out.PathPlace, "the class's assignment list names the path")
	assert.Equal(t, f.path.ID, out.LearningPathID)
}

// The learner's card places each lab of a class in its path.
func TestCatalogue_PlacesAClassLabInItsPath(t *testing.T) {
	db := freshTestDB(t)
	first, second := newLaunchableScenario(t, db, "path-first"), newLaunchableScenario(t, db, "path-second")
	single := newLaunchableScenario(t, db, "on-its-own")
	class := newGroupWithMember(t, db, "path-class", "path-learner")
	path := seedLearningPath(t, db, models.LearningPath{Title: "Networking", ScenarioIDs: []uuid.UUID{first.ID, second.ID}})
	putPathOnClass(t, db, class.ID, path)
	createScenarioAssignment(t, db, single.ID, &class.ID, nil, "group")

	cards := availableCards(t, db, "path-learner")

	place := cards[second.ID.String()]["assignments"].([]any)[0].(map[string]any)
	assert.Equal(t, path.ID.String(), place["learning_path_id"])
	assert.Equal(t, "Networking", place["learning_path_title"])
	assert.EqualValues(t, 2, place["path_position"])
	assert.EqualValues(t, 2, place["path_lab_count"])
	assert.NotContains(t, cards[single.ID.String()]["assignments"].([]any)[0].(map[string]any), "learning_path_id")
}

// A path's edit reaches only open classes: an archived class's assignments,
// results and grades are history, and stay as they were.
func TestClassPath_AnEditLeavesAnArchivedClassAlone(t *testing.T) {
	f := newClassPathFixture(t)
	archived := createTestGroupInOrg(t, f.db, f.school, "school-teacher")
	putPathOnClass(t, f.db, archived, f.path)
	require.NoError(t, f.db.Model(&groupModels.ClassGroup{}).Where("id = ?", archived).Update("archived_at", time.Now()).Error)

	w := callTemplates(t, learningPathRouter(t, f.db, "school-teacher", asMember), http.MethodPatch,
		"/learning-paths/"+f.path.ID.String(), map[string]any{"scenario_ids": []uuid.UUID{f.first.ID}})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var kept models.ScenarioAssignment
	require.NoError(t, f.db.First(&kept, "group_id = ? AND scenario_id = ?", archived, f.last.ID).Error)
	assert.True(t, kept.IsActive, "the archived class's assignment stays active")
	require.NotNil(t, kept.LearningPathID)
	assert.Equal(t, f.path.ID, *kept.LearningPathID)
}

func classIDsOf(t *testing.T, body []byte) []uuid.UUID {
	t.Helper()
	var read struct {
		Classes []struct {
			ID   uuid.UUID `json:"id"`
			Name string    `json:"name"`
		} `json:"classes"`
	}
	require.NoError(t, json.Unmarshal(body, &read))
	ids := []uuid.UUID{}
	for _, class := range read.Classes {
		assert.NotEmpty(t, class.Name)
		ids = append(ids, class.ID)
	}
	return ids
}

// A public path's classes are listed to a reader within the organizations
// where they teach, never to a learner; an administrator sees them all.
func TestClassPath_APathListsOnlyTheReadersOrganizationsClasses(t *testing.T) {
	f := newClassPathFixture(t)
	public := publicLab(t, f.db, "public-lab")
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Shared", IsPublic: true, ScenarioIDs: []uuid.UUID{public.ID}})
	elsewhere := createTestOrg(t, f.db, "elsewhere-owner")
	theirClass := createTestGroupInOrg(t, f.db, elsewhere, "elsewhere-owner")
	putPathOnClass(t, f.db, f.class, path)
	putPathOnClass(t, f.db, theirClass, path)
	addOrgMember(t, f.db, f.school, "school-reader", "teacher")
	subscribeToPathsPlan(t, f.db, "school-reader", true)
	at := "/learning-paths/" + path.ID.String()

	w := callTemplates(t, learningPathRouter(t, f.db, "school-reader", asMember), http.MethodGet, at, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []uuid.UUID{f.class}, classIDsOf(t, w.Body.Bytes()))

	w = callTemplates(t, learningPathRouter(t, f.db, "platform-admin", asAdministrator), http.MethodGet, at, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.ElementsMatch(t, []uuid.UUID{f.class, theirClass}, classIDsOf(t, w.Body.Bytes()))
	subscribeToPathsPlan(t, f.db, "school-learner", true)
	w = callTemplates(t, learningPathRouter(t, f.db, "school-learner", asMember), http.MethodGet, at, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, classIDsOf(t, w.Body.Bytes()), "a learner of the school sees none of its classes")
}

// Assigning a path to a class takes the right to write paths in its
// organization (CanWriteLearningPathsIn); dating it and taking it off take the
// class's manager only, as any edit of the class's assignments does.
func TestClassPath_TheClassRoutesNeedTheRightToWritePaths(t *testing.T) {
	f := newClassPathFixture(t)
	addGroupMember(t, f.db, f.class, "unplanned-teacher", "manager")
	putPathOnClass(t, f.db, f.class, f.path)
	r := classPathRouter(t, f.db, "unplanned-teacher")

	assert.Equal(t, http.StatusForbidden, f.assignPath(t, r, f.path.ID).Code)
	assert.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, f.pathURL(), map[string]any{"deadline": nil}).Code)
	assert.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, f.pathURL(), nil).Code)
}

// The owner of a class of no organization manages its migrated path, which
// the migration filed under their personal organization: they date it and
// take it off the class.
func TestClassPath_TheOwnerOfAClassOfNoOrganizationManagesItsMigratedPath(t *testing.T) {
	db := freshTestDB(t)
	createPersonalOrgOf(t, db, "solo-trainer")
	class := createClassGroup(t, db, "solo-class", "solo-trainer", nil)
	addGroupMember(t, db, class.ID, "solo-trainer", "manager")
	fileUnderCourse(t, db, class.ID, newLaunchableScenario(t, db, "solo-lab"), "Linux", "solo-trainer", time.Now())
	require.NoError(t, services.MigrateCourseNamesToPaths(db))
	path := pathsOf(t, db)[0]
	r := classPathRouter(t, db, "solo-trainer")
	at := "/teacher/groups/" + class.ID.String() + "/learning-paths/" + path.ID.String()

	assert.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, at, map[string]any{"deadline": time.Now().Add(time.Hour)}).Code)
	assert.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, at, nil).Code)
}

// A lab taken off a path stays readable in the class's results, as a lab its
// trainer switched off does: its assignment is switched off, still names its
// former path and says it left it, and its completions still count. Put back
// on the path, it comes back.
func TestClassPath_ALabTakenOffThePathKeepsItsResults(t *testing.T) {
	f := newClassPathFixture(t)
	putPathOnClass(t, f.db, f.class, f.path)
	seedRunOfLab(t, f.db, f.last.ID, "school-learner", "completed", false)
	editor := learningPathRouter(t, f.db, "school-teacher", asMember)
	at := "/learning-paths/" + f.path.ID.String()

	w := callTemplates(t, editor, http.MethodPatch, at, map[string]any{"scenario_ids": []uuid.UUID{f.first.ID}})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	removed := f.classAssignments(t)[f.last.ID]
	assert.False(t, removed.IsActive)
	assert.True(t, removed.RemovedFromPath)
	require.NotNil(t, removed.LearningPathID, "it keeps its former path")
	assert.Equal(t, f.path.ID, *removed.LearningPathID)
	progress, err := services.NewTeacherDashboardService(f.db, nil, nil).GetGroupAssignmentsProgress(f.class)
	require.NoError(t, err)
	completed := map[uuid.UUID]int{}
	for _, row := range progress {
		completed[row.ScenarioID] = row.CompletedCount
	}
	assert.Equal(t, 1, completed[f.last.ID], "its completions still count in the results")
	lock, err := scenarioHooks.ClassPathLocks(f.db, f.class, f.last.ID, []string{"school-learner"})
	require.NoError(t, err)
	assert.Empty(t, lock, "a lab no longer on the path is held by none of it")

	w = callTemplates(t, editor, http.MethodPatch, at, map[string]any{"scenario_ids": []uuid.UUID{f.first.ID, f.last.ID}})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	back := f.classAssignments(t)[f.last.ID]
	assert.True(t, back.IsActive, "put back on the path, it comes back")
	assert.False(t, back.RemovedFromPath)
	assert.Len(t, f.classAssignments(t), 2, "on its own assignment")
}

// The class's list of assignments places each lab in its path, so a
// co-trainer who cannot read a private path still sees its title and order.
func TestClassPath_TheClasssAssignmentsPlaceEachLabInItsPath(t *testing.T) {
	f := newClassPathFixture(t)
	putPathOnClass(t, f.db, f.class, f.path)
	r := classPathRouter(t, f.db, "school-teacher")

	w := callTemplates(t, r, http.MethodGet, "/scenario-assignments?group_id="+f.class.String(), nil)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page.Data, 2)
	for _, row := range page.Data {
		assert.Equal(t, f.path.ID.String(), row["learning_path_id"])
		assert.Equal(t, "Networking", row["learning_path_title"])
		assert.EqualValues(t, 2, row["path_lab_count"])
		wantPosition := 1
		if row["scenario_id"] == f.last.ID.String() {
			wantPosition = 2
		}
		assert.EqualValues(t, wantPosition, row["path_position"])
	}
}

// entityErrorDetails reads the details of a generic route's error body.
func entityErrorDetails(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var answer struct {
		Error struct {
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(body, &answer))
	return answer.Error.Details
}

// The path's dates take RFC 3339 times, and null clears them.
func TestClassPath_ThePathsDatesTakeRFC3339AndNullClears(t *testing.T) {
	f := newClassPathFixture(t)
	r := classPathRouter(t, f.db, "school-teacher")
	require.Equal(t, http.StatusNoContent, f.assignPath(t, r, f.path.ID).Code)
	patch := func(body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/v1"+f.pathURL(), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	}

	patch(`{"start_date": "2027-01-15T09:00:00+01:00", "deadline": "2027-01-29T18:00:00Z"}`)
	set := f.classAssignments(t)[f.first.ID]
	require.NotNil(t, set.StartDate)
	assert.True(t, time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC).Equal(*set.StartDate))
	require.NotNil(t, set.Deadline)
	assert.True(t, time.Date(2027, 1, 29, 18, 0, 0, 0, time.UTC).Equal(*set.Deadline))

	patch(`{"start_date": null, "deadline": null}`)
	cleared := f.classAssignments(t)[f.last.ID]
	assert.Nil(t, cleared.StartDate)
	assert.Nil(t, cleared.Deadline)
}

// An edit brings a class back in line with the path's labs as its trainer
// left them: a lab deleted since is not assigned again, an assignment the
// trainer deleted stays deleted, and a lab the trainer switched off joins
// the path switched off.
func TestClassPath_AnEditRespectsWhatTheTrainerDid(t *testing.T) {
	f := newClassPathFixture(t)
	switchedOff := createTestScenarioForOrg(t, f.db, f.school, "switched-off")
	off := createScenarioAssignment(t, f.db, switchedOff.ID, &f.class, nil, "group")
	require.NoError(t, f.db.Model(off).Update("is_active", false).Error)
	putPathOnClass(t, f.db, f.class, f.path)
	require.NoError(t, f.db.Where("group_id = ? AND scenario_id = ?", f.class, f.first.ID).Delete(&models.ScenarioAssignment{}).Error)
	deletedLab := createTestScenarioForOrg(t, f.db, f.school, "deleted-lab")
	require.NoError(t, f.db.Model(&f.path).Update("scenario_ids", `["`+f.first.ID.String()+`","`+f.last.ID.String()+`","`+deletedLab.ID.String()+`"]`).Error)
	require.NoError(t, f.db.Delete(&deletedLab).Error)
	editor := learningPathRouter(t, f.db, "school-teacher", asMember)

	w := callTemplates(t, editor, http.MethodPatch, "/learning-paths/"+f.path.ID.String(), map[string]any{"title": "Renamed"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assignments := f.classAssignments(t)
	assert.NotContains(t, assignments, f.first.ID, "the assignment the trainer deleted stays deleted")
	assert.NotContains(t, assignments, deletedLab.ID, "a deleted lab is not assigned again")

	w = callTemplates(t, editor, http.MethodPatch, "/learning-paths/"+f.path.ID.String(),
		map[string]any{"scenario_ids": []uuid.UUID{f.first.ID, f.last.ID, switchedOff.ID}})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	joined := f.classAssignments(t)[switchedOff.ID]
	require.NotNil(t, joined.LearningPathID)
	assert.Equal(t, f.path.ID, *joined.LearningPathID)
	assert.False(t, joined.IsActive, "a lab its trainer switched off joins the path switched off")
}

// A switched-off lab of another of the class's paths is still that path's:
// assigning a second path holding it is refused.
func TestClassPath_ASwitchedOffLabOfAnotherPathIsNotTakenOver(t *testing.T) {
	f := newClassPathFixture(t)
	other := seedLearningPath(t, f.db, models.LearningPath{Title: "Security", OrganizationID: &f.school,
		CreatedByID: "school-teacher", ScenarioIDs: []uuid.UUID{f.last.ID}})
	putPathOnClass(t, f.db, f.class, other)
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("group_id = ?", f.class).Update("is_active", false).Error)

	w := f.assignPath(t, classPathRouter(t, f.db, "school-teacher"), f.path.ID)

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, other.ID, *f.classAssignments(t)[f.last.ID].LearningPathID)
}

// A lab taken off the path no longer takes its dates: the path's dates skip
// it, and its own date edit is accepted again.
func TestClassPath_ALabTakenOffThePathKeepsItsOwnDates(t *testing.T) {
	f := newClassPathFixture(t)
	r := classPathRouter(t, f.db, "school-teacher")
	require.Equal(t, http.StatusNoContent, f.assignPath(t, r, f.path.ID).Code)
	require.NoError(t, f.db.Model(&models.ScenarioAssignment{}).Where("group_id = ? AND scenario_id = ?", f.class, f.last.ID).
		Updates(map[string]any{"is_active": false, "removed_from_path": true}).Error)
	deadline := time.Now().Add(72 * time.Hour).Truncate(time.Second)

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, f.pathURL(), map[string]any{"deadline": deadline}).Code)
	assert.Nil(t, f.classAssignments(t)[f.last.ID].Deadline, "the path's dates skip a lab it removed")
	removed := f.classAssignments(t)[f.last.ID]
	w := callTemplates(t, r, http.MethodPatch, "/scenario-assignments/"+removed.ID.String(), map[string]any{"deadline": deadline})
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

// refuseAssigning is an assignment hook that refuses one lab, as a real rule
// would refuse it.
type refuseAssigning struct {
	hooks.BaseHook
	lab uuid.UUID
}

func (h *refuseAssigning) Execute(ctx *hooks.HookContext) error {
	if a, ok := ctx.NewEntity.(*models.ScenarioAssignment); ok && a.ScenarioID == h.lab {
		return entityErrors.NewForbiddenError("this lab may not be assigned here")
	}
	return nil
}

// Assigning a path is all or nothing: a lab refused leaves none of the
// path's labs assigned and the class's own assignments as they were.
func TestClassPath_AssigningAPathIsAllOrNothing(t *testing.T) {
	f := newClassPathFixture(t)
	third := createTestScenarioForOrg(t, f.db, f.school, "school-lab-three")
	f.path.ScenarioIDs = []uuid.UUID{f.first.ID, f.last.ID, third.ID}
	require.NoError(t, f.db.Save(&f.path).Error)
	r := classPathRouter(t, f.db, "school-teacher")
	refusal := &refuseAssigning{lab: third.ID, BaseHook: hooks.BaseHook{Name: "test_refuse_lab", EntityName: "ScenarioAssignment",
		Enabled: true, Priority: 50, HookTypes: []hooks.HookType{hooks.BeforeCreate}}}
	require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(refusal))
	t.Cleanup(func() { _ = hooks.GlobalHookRegistry.UnregisterHook("test_refuse_lab") })

	w := f.assignPath(t, r, f.path.ID)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Empty(t, f.classAssignments(t), "nothing of the path is assigned")
}

// The path's dates edit sets only the dates it sends: a deadline alone leaves
// the start as it was.
func TestClassPath_ThePathsDatesEditSetsOnlyWhatItSends(t *testing.T) {
	f := newClassPathFixture(t)
	r := classPathRouter(t, f.db, "school-teacher")
	start := time.Now().Add(time.Hour).Truncate(time.Second)
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPost, "/teacher/groups/"+f.class.String()+"/learning-paths",
		map[string]any{"learning_path_id": f.path.ID, "start_date": start}).Code)

	w := callTemplates(t, r, http.MethodPatch, f.pathURL(), map[string]any{"deadline": start.Add(48 * time.Hour)})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	kept := f.classAssignments(t)[f.first.ID]
	require.NotNil(t, kept.StartDate, "the start it did not send stays")
	assert.True(t, start.Equal(*kept.StartDate))
	require.NotNil(t, kept.Deadline)
}

// A platform draft may hold any organization's lab, but its edit assigns a
// class only the labs that may go to the class's organization.
func TestClassPath_AnEditNeverAssignsAnotherOrganizationsLab(t *testing.T) {
	f := newClassPathFixture(t)
	public := publicLab(t, f.db, "public-lab")
	draft := seedLearningPath(t, f.db, models.LearningPath{Title: "Platform draft", ScenarioIDs: []uuid.UUID{public.ID}})
	putPathOnClass(t, f.db, f.class, draft)
	elsewhere := createTestOrg(t, f.db, "elsewhere-owner")
	theirs := createTestScenarioForOrg(t, f.db, elsewhere, "their-lab")

	w := callTemplates(t, learningPathRouter(t, f.db, "platform-admin", asAdministrator), http.MethodPatch,
		"/learning-paths/"+draft.ID.String(), map[string]any{"scenario_ids": []uuid.UUID{public.ID, theirs.ID}})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.NotContains(t, f.classAssignments(t), theirs.ID, "another organization's lab stays out of the class")
}

// A path emptied and then given its labs back gives its classes the labs
// back: the sync finds a path's classes by any assignment of it.
func TestClassPath_APathEmptiedThenRefilledGivesItsClassesTheLabsBack(t *testing.T) {
	f := newClassPathFixture(t)
	putPathOnClass(t, f.db, f.class, f.path)
	editor := learningPathRouter(t, f.db, "school-teacher", asMember)
	at := "/learning-paths/" + f.path.ID.String()

	require.Equal(t, http.StatusNoContent, callTemplates(t, editor, http.MethodPatch, at, map[string]any{"scenario_ids": []uuid.UUID{}}).Code)
	require.Equal(t, http.StatusNoContent, callTemplates(t, editor, http.MethodPatch, at,
		map[string]any{"scenario_ids": []uuid.UUID{f.first.ID, f.last.ID}}).Code)

	back := f.classAssignments(t)[f.first.ID]
	assert.True(t, back.IsActive)
	assert.False(t, back.RemovedFromPath)
}

// An archived lab is still the path's: a rename switches nothing off, not
// even when every lab of the path is archived.
func TestClassPath_ARenameLeavesArchivedLabsOn(t *testing.T) {
	for _, archiveAll := range []bool{false, true} {
		f := newClassPathFixture(t)
		putPathOnClass(t, f.db, f.class, f.path)
		archived := []uuid.UUID{f.last.ID}
		if archiveAll {
			archived = append(archived, f.first.ID)
		}
		require.NoError(t, f.db.Model(&models.Scenario{}).Where("id IN ?", archived).Update("archived_at", time.Now()).Error)

		w := callTemplates(t, learningPathRouter(t, f.db, "school-teacher", asMember), http.MethodPatch,
			"/learning-paths/"+f.path.ID.String(), map[string]any{"title": "Renamed"})

		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
		kept := f.classAssignments(t)[f.last.ID]
		assert.True(t, kept.IsActive, "all archived: %v", archiveAll)
		assert.False(t, kept.RemovedFromPath, "all archived: %v", archiveAll)
	}
}

// Only a deleted assignment of the path blocks the lab: a standalone one the
// trainer deleted long before does not keep a lab the path gains out.
func TestClassPath_AnOldDeletedAssignmentDoesNotKeepOutALabThePathGains(t *testing.T) {
	f := newClassPathFixture(t)
	putPathOnClass(t, f.db, f.class, f.path)
	extra := createTestScenarioForOrg(t, f.db, f.school, "extra-lab")
	old := createScenarioAssignment(t, f.db, extra.ID, &f.class, nil, "group")
	require.NoError(t, f.db.Delete(old).Error)

	w := callTemplates(t, learningPathRouter(t, f.db, "school-teacher", asMember), http.MethodPatch,
		"/learning-paths/"+f.path.ID.String(), map[string]any{"scenario_ids": []uuid.UUID{f.first.ID, f.last.ID, extra.ID}})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Contains(t, f.classAssignments(t), extra.ID)
}

// A lab another path of the class removed is free: moved from one path to
// another, it joins the new one, switched on.
func TestClassPath_ALabMovesFromOnePathToAnotherInTheClass(t *testing.T) {
	f := newClassPathFixture(t)
	moved := createTestScenarioForOrg(t, f.db, f.school, "moved-lab")
	q := seedLearningPath(t, f.db, models.LearningPath{Title: "Q", OrganizationID: &f.school, CreatedByID: "school-teacher",
		ScenarioIDs: []uuid.UUID{moved.ID}})
	putPathOnClass(t, f.db, f.class, f.path)
	putPathOnClass(t, f.db, f.class, q)
	editor := learningPathRouter(t, f.db, "school-teacher", asMember)

	require.Equal(t, http.StatusNoContent, callTemplates(t, editor, http.MethodPatch, "/learning-paths/"+q.ID.String(),
		map[string]any{"scenario_ids": []uuid.UUID{}}).Code)
	require.Equal(t, http.StatusNoContent, callTemplates(t, editor, http.MethodPatch, "/learning-paths/"+f.path.ID.String(),
		map[string]any{"scenario_ids": []uuid.UUID{f.first.ID, f.last.ID, moved.ID}}).Code)

	a := f.classAssignments(t)[moved.ID]
	require.NotNil(t, a.LearningPathID)
	assert.Equal(t, f.path.ID, *a.LearningPathID)
	assert.True(t, a.IsActive)
	assert.False(t, a.RemovedFromPath)
}

// A class of no organization takes its owner's personal organization's labs
// from its path's edits: the organization its paths belong to
// (ClassPathOrganization).
func TestClassPath_AnEditAssignsAClassOfNoOrganizationItsOwnersLabs(t *testing.T) {
	db := freshTestDB(t)
	personal := createPersonalOrgOf(t, db, "solo-trainer")
	class := createClassGroup(t, db, "solo-class", "solo-trainer", nil)
	fileUnderCourse(t, db, class.ID, publicLab(t, db, "solo-lab"), "Linux", "solo-trainer", time.Now())
	require.NoError(t, services.MigrateCourseNamesToPaths(db))
	path := pathsOf(t, db)[0]
	owned := createTestScenarioForOrg(t, db, personal, "personal-lab")

	w := callTemplates(t, learningPathRouter(t, db, "platform-admin", asAdministrator), http.MethodPatch,
		"/learning-paths/"+path.ID.String(), map[string]any{"scenario_ids": append(path.ScenarioIDs, owned.ID)})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var count int64
	require.NoError(t, db.Model(&models.ScenarioAssignment{}).Where("group_id = ? AND scenario_id = ?", class.ID, owned.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

// Assigning a path is the trainer's say: it assigns every lab of the path,
// one they deleted before included, even after taking the path off.
func TestClassPath_ReassigningAPathBringsBackALabTheTrainerDeleted(t *testing.T) {
	f := newClassPathFixture(t)
	r := classPathRouter(t, f.db, "school-teacher")
	require.Equal(t, http.StatusNoContent, f.assignPath(t, r, f.path.ID).Code)
	require.NoError(t, f.db.Where("group_id = ? AND scenario_id = ?", f.class, f.first.ID).Delete(&models.ScenarioAssignment{}).Error)
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, f.pathURL(), nil).Code)

	require.Equal(t, http.StatusNoContent, f.assignPath(t, r, f.path.ID).Code)

	back, assigned := f.classAssignments(t)[f.first.ID]
	require.True(t, assigned, "the deleted lab is assigned again")
	require.NotNil(t, back.LearningPathID)
	assert.Equal(t, f.path.ID, *back.LearningPathID)
}

// One rule says which labs a class of no organization may run: its owner's
// personal organization's (ClassPathOrganization). The lab a path's edit
// gives such a class is one its owner may also assign to it by hand.
func TestClassPath_AClassOfNoOrganizationTakesItsOwnersLabsByHandToo(t *testing.T) {
	db := freshTestDB(t)
	personal := createPersonalOrgOf(t, db, "solo-trainer")
	class := createClassGroup(t, db, "solo-class", "solo-trainer", nil)
	addGroupMember(t, db, class.ID, "solo-trainer", "manager")
	owned := createTestScenarioForOrg(t, db, personal, "personal-lab")
	require.NoError(t, db.Model(owned).Update("created_by_id", "solo-trainer").Error)
	r := classPathRouter(t, db, "solo-trainer")

	w := callTemplates(t, r, http.MethodPost, "/scenario-assignments",
		map[string]any{"scenario_id": owned.ID, "group_id": class.ID, "scope": "group", "is_active": true})

	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}
