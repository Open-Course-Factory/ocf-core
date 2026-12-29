package scenarios_test

// Trainers write learning paths (#713, slice 2): a teacher of an organization
// whose plan runs classrooms writes that organization's paths; its author or a
// manager edits and deletes one.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	entityManagementModels "soli/formations/src/entityManagement/models"
	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
)

// subscribeToClassroomPlan gives userID an active personal plan that runs
// classrooms or not.
func subscribeToClassroomPlan(t *testing.T, db *gorm.DB, userID string, runsClassrooms bool) {
	t.Helper()
	plan := &paymentModels.SubscriptionPlan{BaseModel: entityManagementModels.BaseModel{ID: uuid.New()},
		Name: "Classroom plan of " + userID, IsActive: true, Currency: "eur", BillingInterval: "month",
		GroupManagementEnabled: runsClassrooms}
	require.NoError(t, db.Create(plan).Error)
	require.NoError(t, db.Create(&paymentModels.UserSubscription{UserID: userID, SubscriptionPlanID: plan.ID,
		Status: "active", SubscriptionType: "personal"}).Error)
}

type schoolFixture struct {
	db     *gorm.DB
	school uuid.UUID
	lab    models.Scenario // a lab of the school
}

// newSchoolFixture is a school whose owner, manager and teacher run
// classrooms, with a learner and a teacher on a plan without classrooms.
func newSchoolFixture(t *testing.T) schoolFixture {
	t.Helper()
	db := freshTestDB(t)
	f := schoolFixture{db: db, school: createTestOrg(t, db, "school-owner")}
	for user, role := range map[string]orgModels.OrganizationMemberRole{
		"school-manager": orgModels.OrgRoleManager, "school-teacher": "teacher", "other-teacher": "teacher",
		"unplanned-teacher": "teacher", "school-learner": orgModels.OrgRoleMember,
	} {
		addOrgMember(t, db, f.school, user, role)
		subscribeToClassroomPlan(t, db, user, user != "unplanned-teacher")
	}
	f.lab = models.Scenario{Name: "school-lab", Title: "School lab", CreatedByID: "school-teacher", OrganizationID: &f.school,
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "xs"})}
	require.NoError(t, db.Create(&f.lab).Error)
	return f
}

func (f schoolFixture) path(labs ...uuid.UUID) map[string]any {
	return map[string]any{"title": "Networking", "organization_id": f.school, "scenario_ids": labs}
}

// A teacher of the school whose plan runs classrooms writes its paths, as
// their author whatever the body says; a learner, a teacher without that
// plan, and a path of no organization or a public one are refused.
func TestLearningPathAuthoring_ATeacherWithClassroomsWritesTheSchoolsPaths(t *testing.T) {
	f := newSchoolFixture(t)
	public := publicLab(t, f.db, "public-lab")
	teacher := learningPathRouter(t, f.db, "school-teacher", asMember)

	body := f.path(f.lab.ID, public.ID)
	body["created_by_id"] = "someone-else"
	w := callTemplates(t, teacher, http.MethodPost, "/learning-paths", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created models.LearningPath
	require.NoError(t, f.db.First(&created, "organization_id = ?", f.school).Error)
	assert.Equal(t, "school-teacher", created.CreatedByID)
	assert.Equal(t, []uuid.UUID{f.lab.ID, public.ID}, created.ScenarioIDs)

	noOrganization := map[string]any{"title": "Mine", "scenario_ids": []uuid.UUID{public.ID}}
	madePublic := f.path(public.ID)
	madePublic["is_public"] = true
	for name, c := range map[string]struct {
		user string
		body map[string]any
	}{
		"a learner of the school":      {"school-learner", f.path(public.ID)},
		"a teacher without classrooms": {"unplanned-teacher", f.path(public.ID)},
		"a path of no organization":    {"school-teacher", noOrganization},
		"a public path":                {"school-teacher", madePublic},
	} {
		w := callTemplates(t, learningPathRouter(t, f.db, c.user, asMember), http.MethodPost, "/learning-paths", c.body)
		assert.Equal(t, http.StatusForbidden, w.Code, "%s: %s", name, w.Body.String())
	}
}

// Its author or a manager of its organization edits and deletes a path;
// another teacher of the school, even one it is shared with, does not.
func TestLearningPathAuthoring_TheAuthorOrAManagerEditsAndDeletes(t *testing.T) {
	f := newSchoolFixture(t)
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Networking", OrganizationID: &f.school,
		CreatedByID: "school-teacher", SharedInOrg: true, ScenarioIDs: []uuid.UUID{f.lab.ID}})
	at := "/learning-paths/" + path.ID.String()

	other := learningPathRouter(t, f.db, "other-teacher", asMember)
	assert.Equal(t, http.StatusForbidden, callTemplates(t, other, http.MethodPatch, at, map[string]any{"title": "Theirs"}).Code)
	assert.Equal(t, http.StatusForbidden, callTemplates(t, other, http.MethodDelete, at, nil).Code)

	w := callTemplates(t, learningPathRouter(t, f.db, "school-teacher", asMember), http.MethodPatch, at, map[string]any{"title": "Renamed"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = callTemplates(t, learningPathRouter(t, f.db, "school-manager", asMember), http.MethodPatch, at, map[string]any{"locked_order": true})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var saved models.LearningPath
	require.NoError(t, f.db.First(&saved, "id = ?", path.ID).Error)
	assert.Equal(t, "Renamed", saved.Title)
	assert.True(t, saved.LockedOrder)

	assert.Equal(t, http.StatusNoContent, callTemplates(t, learningPathRouter(t, f.db, "school-manager", asMember), http.MethodDelete, at, nil).Code)
}

// Each read tells the caller whether they may edit and delete the path, from
// the declared rules, so the front never copies them: its author and a manager
// may, another teacher it is shared with may not.
func TestLearningPathRead_PermissionsFollowTheDeclaredRules(t *testing.T) {
	f := newSchoolFixture(t)
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Networking", OrganizationID: &f.school,
		CreatedByID: "school-teacher", SharedInOrg: true, ScenarioIDs: []uuid.UUID{f.lab.ID}})
	type read struct {
		Permissions access.RowPermissions `json:"permissions"`
	}
	for user, want := range map[string]access.RowPermissions{
		"school-teacher": {Update: true, Delete: true},
		"school-manager": {Update: true, Delete: true},
		"other-teacher":  {},
	} {
		r := learningPathRouter(t, f.db, user, asMember)
		w := callTemplates(t, r, http.MethodGet, "/learning-paths/"+path.ID.String(), nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var one read
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &one))
		assert.Equal(t, want, one.Permissions, "GET one, %s", user)

		w = callTemplates(t, r, http.MethodGet, "/learning-paths", nil)
		var page struct {
			Data []read `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		require.Len(t, page.Data, 1, user)
		assert.Equal(t, want, page.Data[0].Permissions, "list, %s", user)
	}

	w := callTemplates(t, learningPathRouter(t, f.db, "school-teacher", asMember), http.MethodPost, "/learning-paths", f.path(f.lab.ID))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created read
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	assert.Equal(t, access.RowPermissions{Update: true, Delete: true}, created.Permissions, "the created path")
}

// A description is capped at 2000 characters, on create and on edit.
func TestLearningPathAuthoring_ADescriptionOver2000CharactersRefused(t *testing.T) {
	f := newSchoolFixture(t)
	teacher := learningPathRouter(t, f.db, "school-teacher", asMember)
	tooLong := strings.Repeat("é", 2001)

	body := f.path(f.lab.ID)
	body["description"] = tooLong
	assert.Equal(t, http.StatusBadRequest, callTemplates(t, teacher, http.MethodPost, "/learning-paths", body).Code)
	body["description"] = strings.Repeat("é", 2000)
	require.Equal(t, http.StatusCreated, callTemplates(t, teacher, http.MethodPost, "/learning-paths", body).Code)

	var path models.LearningPath
	require.NoError(t, f.db.First(&path, "organization_id = ?", f.school).Error)
	w := callTemplates(t, teacher, http.MethodPatch, "/learning-paths/"+path.ID.String(), map[string]any{"description": tooLong})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// The edit form always sends is_public: false. On a path holding a lab archived
// since, that body renames it and leaves its labs as stored: the publicity it
// sends is no change, so the labs are not checked again.
func TestLearningPathAuthoring_TheEditFormsBodyRenamesAPathHoldingAnArchivedLab(t *testing.T) {
	f := newSchoolFixture(t)
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Networking", OrganizationID: &f.school,
		CreatedByID: "school-teacher", ScenarioIDs: []uuid.UUID{f.lab.ID}})
	require.NoError(t, f.db.Model(&f.lab).Update("archived_at", time.Now()).Error)

	body := map[string]any{"title": "Renamed", "description": "Routing first", "shared_in_org": true,
		"locked_order": false, "is_public": false}
	w := callTemplates(t, learningPathRouter(t, f.db, "school-teacher", asMember), http.MethodPatch,
		"/learning-paths/"+path.ID.String(), body)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var saved models.LearningPath
	require.NoError(t, f.db.First(&saved, "id = ?", path.ID).Error)
	assert.Equal(t, "Renamed", saved.Title)
	assert.Equal(t, []uuid.UUID{f.lab.ID}, saved.ScenarioIDs)
}

// A school's path holds the school's own labs and public catalogue labs, never
// another organization's lab, not even one its author teaches with elsewhere.
func TestLearningPathAuthoring_AnotherOrganizationsLabRefused(t *testing.T) {
	f := newSchoolFixture(t)
	elsewhere := createTestOrg(t, f.db, "elsewhere-owner")
	addOrgMember(t, f.db, elsewhere, "school-teacher", "teacher")
	theirs := models.Scenario{Name: "their-lab", Title: "Their lab", CreatedByID: "school-teacher", OrganizationID: &elsewhere,
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "xs"})}
	require.NoError(t, f.db.Create(&theirs).Error)
	teacher := learningPathRouter(t, f.db, "school-teacher", asMember)

	w := callTemplates(t, teacher, http.MethodPost, "/learning-paths", f.path(f.lab.ID, theirs.ID))
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// An author keeps their path only while they teach in its organization: once
// they have left it, or been demoted to a plain member, they neither read it
// (404, as any path they may not read) nor edit nor delete it. A manager of the organization still reads and edits
// the path they left behind.
func TestLearningPathAuthoring_AnAuthorWhoLeftOrWasDemotedLosesTheirPath(t *testing.T) {
	f := newSchoolFixture(t)
	addOrgMember(t, f.db, f.school, "demoted-teacher", orgModels.OrgRoleMember)
	for _, author := range []string{"former-teacher", "demoted-teacher"} {
		path := seedLearningPath(t, f.db, models.LearningPath{Title: "Path of " + author, OrganizationID: &f.school,
			CreatedByID: author, ScenarioIDs: []uuid.UUID{f.lab.ID}})
		at := "/learning-paths/" + path.ID.String()
		r := learningPathRouter(t, f.db, author, asMember)

		assert.Empty(t, listedPaths(t, r), author)
		assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodGet, at, nil).Code, author)
		assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, at, map[string]any{"title": "Mine"}).Code, author)
		assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodDelete, at, nil).Code, author)

		manager := learningPathRouter(t, f.db, "school-manager", asMember)
		assert.Equal(t, http.StatusOK, callTemplates(t, manager, http.MethodGet, at, nil).Code, author)
		w := callTemplates(t, manager, http.MethodPatch, at, map[string]any{"title": "Taken over"})
		require.Equal(t, http.StatusNoContent, w.Code, "%s: %s", author, w.Body.String())
		var saved models.LearningPath
		require.NoError(t, f.db.First(&saved, "id = ?", path.ID).Error)
		assert.Equal(t, "Taken over", saved.Title)
	}
}

// pathLabsRouter serves the labs a trainer may put on a path of an
// organization, as userID asks for them.
func pathLabsRouter(db *gorm.DB, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("userId", userID); c.Set("userRoles", asMember); c.Next() })
	r.GET("/api/v1/organizations/:id/learning-path-labs", scenarioController.NewScenarioManagementController(db).OrgLearningPathLabs)
	return r
}

// The picker lists exactly what the save accepts: the school's own live labs
// and the public catalogue, never another organization's lab nor an archived
// one. A learner of the school gets no list.
func TestLearningPathLabs_ThePickerListsWhatTheSaveAccepts(t *testing.T) {
	f := newSchoolFixture(t)
	public := publicLab(t, f.db, "public-lab")
	archived := models.Scenario{Name: "archived-lab", Title: "Archived lab", CreatedByID: "school-teacher", OrganizationID: &f.school,
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "xs"})}
	require.NoError(t, f.db.Create(&archived).Error)
	require.NoError(t, f.db.Model(&archived).Update("archived_at", time.Now()).Error)
	elsewhere := createTestOrg(t, f.db, "elsewhere-owner")
	theirs := models.Scenario{Name: "their-lab", Title: "Their lab", CreatedByID: "elsewhere-owner", OrganizationID: &elsewhere,
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "xs"})}
	require.NoError(t, f.db.Create(&theirs).Error)

	w := callTemplates(t, pathLabsRouter(f.db, "school-teacher"), http.MethodGet, "/organizations/"+f.school.String()+"/learning-path-labs", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var listed []struct {
		ID       uuid.UUID `json:"id"`
		Title    string    `json:"title"`
		IsPublic bool      `json:"is_public"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listed))
	ids := []uuid.UUID{}
	for _, lab := range listed {
		ids = append(ids, lab.ID)
	}
	assert.ElementsMatch(t, []uuid.UUID{f.lab.ID, public.ID}, ids)

	teacher := learningPathRouter(t, f.db, "school-teacher", asMember)
	w = callTemplates(t, teacher, http.MethodPost, "/learning-paths", f.path(ids...))
	assert.Equal(t, http.StatusCreated, w.Code, "every listed lab saves: %s", w.Body.String())
	for name, left := range map[string]uuid.UUID{"archived": archived.ID, "another organization's": theirs.ID} {
		w = callTemplates(t, teacher, http.MethodPost, "/learning-paths", f.path(f.lab.ID, left))
		assert.Equal(t, http.StatusBadRequest, w.Code, "the %s lab the list leaves out is refused: %s", name, w.Body.String())
	}

	w = callTemplates(t, pathLabsRouter(f.db, "school-learner"), http.MethodGet, "/organizations/"+f.school.String()+"/learning-path-labs", nil)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// The administrators' picker lists what a public path's save accepts: the
// public catalogue, never a private platform lab nor an organization's.
func TestLearningPathLabs_ThePlatformPickerListsWhatAPublicPathAccepts(t *testing.T) {
	f := newSchoolFixture(t)
	public := publicLab(t, f.db, "public-lab")
	private := publicLab(t, f.db, "private-lab")
	require.NoError(t, f.db.Model(&private).Update("is_public", false).Error)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("userId", "platform-admin"); c.Set("userRoles", asAdministrator); c.Next() })
	r.GET("/api/v1/learning-path-labs", scenarioController.NewScenarioManagementController(f.db).PlatformLearningPathLabs)

	w := callTemplates(t, r, http.MethodGet, "/learning-path-labs", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var listed []dto.LearningPathLabOutput
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listed))
	assert.Equal(t, []dto.LearningPathLabOutput{{ID: public.ID, Title: "public-lab", IsPublic: true}}, listed)

	admin := learningPathRouter(t, f.db, "platform-admin", asAdministrator)
	body := map[string]any{"title": "Linux basics", "is_public": true, "scenario_ids": []uuid.UUID{public.ID}}
	w = callTemplates(t, admin, http.MethodPost, "/learning-paths", body)
	assert.Equal(t, http.StatusCreated, w.Code, "every listed lab saves on a public path: %s", w.Body.String())
	for _, left := range []uuid.UUID{private.ID, f.lab.ID} {
		body["scenario_ids"] = []uuid.UUID{public.ID, left}
		assert.Equal(t, http.StatusBadRequest, callTemplates(t, admin, http.MethodPost, "/learning-paths", body).Code)
	}
}

// A refused lab is named in the error's details, so the front can say which
// one: its id always, its title only when the editor may assign it elsewhere,
// so the error tells no other organization's lab title.
func TestLearningPathAuthoring_TheRefusedLabIsNamedToWhoMaySeeIt(t *testing.T) {
	f := newSchoolFixture(t)
	require.NoError(t, f.db.Model(&f.lab).Update("archived_at", time.Now()).Error)
	elsewhere := createTestOrg(t, f.db, "elsewhere-owner")
	theirs := models.Scenario{Name: "their-lab", Title: "Their secret lab", CreatedByID: "elsewhere-owner", OrganizationID: &elsewhere,
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "xs"})}
	require.NoError(t, f.db.Create(&theirs).Error)
	teacher := learningPathRouter(t, f.db, "school-teacher", asMember)

	for refused, want := range map[uuid.UUID]map[string]any{
		f.lab.ID:  {"scenario_id": f.lab.ID.String(), "scenario_title": "School lab"},
		theirs.ID: {"scenario_id": theirs.ID.String()},
	} {
		w := callTemplates(t, teacher, http.MethodPost, "/learning-paths", f.path(refused))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		var answer struct {
			Error struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
		assert.Equal(t, "ENT004", answer.Error.Code)
		assert.Equal(t, "scenario_ids", answer.Error.Details["field"])
		delete(answer.Error.Details, "field")
		delete(answer.Error.Details, "reason")
		assert.Equal(t, want, answer.Error.Details, refused)
	}
}

// Who may write an organization's paths is one rule (CanWriteLearningPathsIn):
// each user gets the same answer from the picker as from creating a path. A
// teacher whose plan runs classrooms writes them; a teacher whose plan runs
// none, a learner, and a plain member who manages one of its classes do not,
// since running classrooms there takes the classroom rank.
func TestLearningPathLabs_ThePickerAdmitsExactlyWhoMayCreate(t *testing.T) {
	f := newSchoolFixture(t)
	addOrgMember(t, f.db, f.school, "class-manager", orgModels.OrgRoleMember)
	subscribeToClassroomPlan(t, f.db, "class-manager", true)
	createTestGroupInOrg(t, f.db, f.school, "class-manager")

	for user, writes := range map[string]bool{
		"school-teacher": true, "class-manager": false, "unplanned-teacher": false, "school-learner": false,
	} {
		picker := callTemplates(t, pathLabsRouter(f.db, user), http.MethodGet, "/organizations/"+f.school.String()+"/learning-path-labs", nil)
		created := callTemplates(t, learningPathRouter(t, f.db, user, asMember), http.MethodPost, "/learning-paths", f.path(f.lab.ID))
		assert.Equal(t, writes, picker.Code == http.StatusOK, "%s on the picker: %s", user, picker.Body.String())
		assert.Equal(t, writes, created.Code == http.StatusCreated, "%s on create: %s", user, created.Body.String())
	}
}

// An edit reaches classes, so its author edits a path only while they may
// write the organization's paths: one whose plan no longer runs classrooms
// neither edits nor deletes it.
func TestLearningPathAuthoring_AnAuthorWhosePlanLapsedNoLongerEdits(t *testing.T) {
	f := newSchoolFixture(t)
	path := seedLearningPath(t, f.db, models.LearningPath{Title: "Networking", OrganizationID: &f.school,
		CreatedByID: "unplanned-teacher", ScenarioIDs: []uuid.UUID{f.lab.ID}})
	r := learningPathRouter(t, f.db, "unplanned-teacher", asMember)
	at := "/learning-paths/" + path.ID.String()

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, at, map[string]any{"title": "Mine"}).Code)
	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodDelete, at, nil).Code)
}

// pathListQueries counts the queries of a teacher's GET /learning-paths over
// n paths of their school.
func pathListQueries(t *testing.T, n int) int64 {
	t.Helper()
	f := newSchoolFixture(t)
	for i := 0; i < n; i++ {
		seedLearningPath(t, f.db, models.LearningPath{Title: fmt.Sprintf("Path %d", i), OrganizationID: &f.school,
			CreatedByID: "school-teacher", SharedInOrg: true, ScenarioIDs: []uuid.UUID{f.lab.ID}})
	}
	r := learningPathRouter(t, f.db, "school-teacher", asMember)
	var count int64
	name := fmt.Sprintf("count_path_list_queries_%d", n)
	require.NoError(t, f.db.Callback().Query().After("gorm:query").Register(name, func(*gorm.DB) { atomic.AddInt64(&count, 1) }))
	t.Cleanup(func() { _ = f.db.Callback().Query().Remove(name) })
	w := callTemplates(t, r, http.MethodGet, "/learning-paths", nil)
	require.NoError(t, f.db.Callback().Query().Remove(name))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return atomic.LoadInt64(&count)
}

// A page of paths costs as many queries whatever its size: each path's
// rights are asked once per organization of the page, not once per path.
func TestLearningPathRead_APageCostsTheSameQueriesWhateverItsSize(t *testing.T) {
	assert.Equal(t, pathListQueries(t, 1), pathListQueries(t, 20))
}
