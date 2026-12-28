package scenarios_test

// Learning paths (#713): an ordered list of labs that platform administrators
// publish, and members whose plan follows paths read.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementModels "soli/formations/src/entityManagement/models"
	entityManagementController "soli/formations/src/entityManagement/routes"
	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

// learningPathRouter serves the generic path routes as userID calls them,
// with the production registration and hooks and Casbin out of the way: the
// rule hook and the read scope answer alone.
func learningPathRouter(t *testing.T, db *gorm.DB, userID string, roles []string) *gin.Engine {
	t.Helper()
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterLearningPath(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	originalDB := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = originalDB })
	pathHooks := []hooks.Hook{hooks.NewRuleHook("LearningPath", *ems.GlobalEntityRegistrationService.GetDeclaredAccess("LearningPath"))}
	for _, hook := range append(pathHooks, scenarioHooks.NewLearningPathHooks(db)...) {
		_ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName())
		require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(hook))
		name := hook.GetName()
		t.Cleanup(func() { _ = hooks.GlobalHookRegistry.UnregisterHook(name) })
	}
	mockEnforcer := authMocks.NewMockEnforcer()
	mockEnforcer.EnforceFunc = func(params ...any) (bool, error) { return true, nil }
	originalEnforcer := casdoor.Enforcer
	casdoor.Enforcer = mockEnforcer
	t.Cleanup(func() { casdoor.Enforcer = originalEnforcer })

	gen := entityManagementController.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
		c.Next()
	})
	api.GET("/learning-paths", gen.GetEntities)
	api.GET("/learning-paths/:id", gen.GetEntity)
	api.POST("/learning-paths", gen.AddEntity)
	api.PATCH("/learning-paths/:id", gen.EditEntity)
	api.DELETE("/learning-paths/:id", func(c *gin.Context) { gen.DeleteEntity(c, true) })
	return r
}

var asAdministrator = []string{"administrator"}
var asMember = []string{"member"}

// subscribeToPathsPlan gives userID an active personal plan that follows
// paths or not.
func subscribeToPathsPlan(t *testing.T, db *gorm.DB, userID string, followsPaths bool) {
	t.Helper()
	plan := &paymentModels.SubscriptionPlan{BaseModel: entityManagementModels.BaseModel{ID: uuid.New()},
		Name: "Plan of " + userID, IsActive: true, Currency: "eur", BillingInterval: "month",
		LearningPathsEnabled: followsPaths}
	require.NoError(t, db.Create(plan).Error)
	require.NoError(t, db.Create(&paymentModels.UserSubscription{UserID: userID, SubscriptionPlanID: plan.ID,
		Status: "active", SubscriptionType: "personal"}).Error)
}

// publicLab creates a lab of the public catalogue.
func publicLab(t *testing.T, db *gorm.DB, name string) models.Scenario {
	t.Helper()
	lab := models.Scenario{Name: name, Title: name, Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "xs"}), CreatedByID: "author", IsPublic: true}
	require.NoError(t, db.Create(&lab).Error)
	return lab
}

func seedLearningPath(t *testing.T, db *gorm.DB, path models.LearningPath) models.LearningPath {
	t.Helper()
	if path.CreatedByID == "" {
		path.CreatedByID = "platform-admin"
	}
	require.NoError(t, db.Create(&path).Error)
	return path
}

type listedPath struct {
	ID          uuid.UUID   `json:"id"`
	Title       string      `json:"title"`
	ScenarioIDs []uuid.UUID `json:"scenario_ids"`
}

func listedPaths(t *testing.T, r *gin.Engine) []listedPath {
	t.Helper()
	w := callTemplates(t, r, http.MethodGet, "/learning-paths", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []listedPath `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	return page.Data
}

func pathTitles(paths []listedPath) []string {
	titles := []string{}
	for _, path := range paths {
		titles = append(titles, path.Title)
	}
	return titles
}

func TestLearningPathRead_PublicPathsFollowThePlan(t *testing.T) {
	db := freshTestDB(t)
	lab := publicLab(t, db, "first-steps")
	seedLearningPath(t, db, models.LearningPath{Title: "Linux basics", IsPublic: true, ScenarioIDs: []uuid.UUID{lab.ID}})
	subscribeToPathsPlan(t, db, "solo-learner", true)
	subscribeToPathsPlan(t, db, "free-learner", false)

	assert.Equal(t, []string{"Linux basics"}, pathTitles(listedPaths(t, learningPathRouter(t, db, "solo-learner", asMember))))
	assert.Empty(t, listedPaths(t, learningPathRouter(t, db, "free-learner", asMember)), "the free plan follows no path")
}

// An organization's paths are its trainers': a teacher reads the shared ones
// and their own drafts, a manager every one. A learner of the organization,
// in one of its classes or not, reads none: a class's paths reach its learners
// through its assignments. Another organization sees nothing, and a path set
// public in an organization is not public.
func TestLearningPathRead_OrganizationPathsAreItsTrainers(t *testing.T) {
	db := freshTestDB(t)
	school := createTestOrg(t, db, "school-owner")
	addOrgMember(t, db, school, "school-owner", orgModels.OrgRoleOwner)
	addOrgMember(t, db, school, "school-teacher", "teacher")
	addOrgMember(t, db, school, "school-learner", orgModels.OrgRoleMember)
	class := createTestGroupInOrg(t, db, school, "school-teacher")
	addGroupMember(t, db, class, "school-learner", "member")
	other := createTestOrg(t, db, "other-owner")
	addOrgMember(t, db, other, "other-teacher", "teacher")
	seedLearningPath(t, db, models.LearningPath{Title: "School path", OrganizationID: &school, SharedInOrg: true})
	seedLearningPath(t, db, models.LearningPath{Title: "Teacher draft", OrganizationID: &school, CreatedByID: "school-teacher"})
	seedLearningPath(t, db, models.LearningPath{Title: "Colleague draft", OrganizationID: &school, CreatedByID: "colleague"})
	seedLearningPath(t, db, models.LearningPath{Title: "Not public", OrganizationID: &school, IsPublic: true, CreatedByID: "colleague"})
	for _, user := range []string{"school-learner", "other-teacher"} {
		subscribeToPathsPlan(t, db, user, true)
	}

	assert.Empty(t, listedPaths(t, learningPathRouter(t, db, "school-learner", asMember)), "a class learner reads no organization path")
	assert.Empty(t, listedPaths(t, learningPathRouter(t, db, "other-teacher", asMember)))
	assert.ElementsMatch(t, []string{"School path", "Teacher draft"}, pathTitles(listedPaths(t, learningPathRouter(t, db, "school-teacher", asMember))))
	assert.ElementsMatch(t, []string{"School path", "Teacher draft", "Colleague draft", "Not public"},
		pathTitles(listedPaths(t, learningPathRouter(t, db, "school-owner", asMember))))
}

// A public path lists only the labs still in the public catalogue, in its
// order: a lab made private, archived or deleted drops out of it.
func TestLearningPathRead_DropsTheLabsThatLeftThePublicCatalogue(t *testing.T) {
	db := freshTestDB(t)
	first, private, archived, deleted, last := publicLab(t, db, "first"), publicLab(t, db, "private"), publicLab(t, db, "archived"), publicLab(t, db, "deleted"), publicLab(t, db, "last")
	path := seedLearningPath(t, db, models.LearningPath{Title: "Linux basics", IsPublic: true,
		ScenarioIDs: []uuid.UUID{last.ID, private.ID, archived.ID, deleted.ID, first.ID}})
	require.NoError(t, db.Model(&private).Update("is_public", false).Error)
	require.NoError(t, db.Model(&archived).Update("archived_at", time.Now()).Error)
	require.NoError(t, db.Delete(&deleted).Error)
	subscribeToPathsPlan(t, db, "solo-learner", true)
	r := learningPathRouter(t, db, "solo-learner", asMember)

	listed := listedPaths(t, r)
	require.Len(t, listed, 1)
	assert.Equal(t, []uuid.UUID{last.ID, first.ID}, listed[0].ScenarioIDs)
	w := callTemplates(t, r, http.MethodGet, "/learning-paths/"+path.ID.String(), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var one listedPath
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &one))
	assert.Equal(t, []uuid.UUID{last.ID, first.ID}, one.ScenarioIDs)
}

// Only platform administrators write paths in this slice: a member, even a
// paying one, is refused every write.
func TestLearningPathWrite_MembersRefused_AdministratorsWrite(t *testing.T) {
	db := freshTestDB(t)
	lab := publicLab(t, db, "first-steps")
	path := seedLearningPath(t, db, models.LearningPath{Title: "Linux basics", IsPublic: true, ScenarioIDs: []uuid.UUID{lab.ID}})
	subscribeToPathsPlan(t, db, "solo-learner", true)
	member := learningPathRouter(t, db, "solo-learner", asMember)
	body := map[string]any{"title": "Mine", "is_public": true, "scenario_ids": []uuid.UUID{lab.ID}}

	assert.Equal(t, http.StatusForbidden, callTemplates(t, member, http.MethodPost, "/learning-paths", body).Code)
	assert.Equal(t, http.StatusForbidden, callTemplates(t, member, http.MethodPatch, "/learning-paths/"+path.ID.String(), map[string]any{"title": "Mine"}).Code)
	assert.Equal(t, http.StatusForbidden, callTemplates(t, member, http.MethodDelete, "/learning-paths/"+path.ID.String(), nil).Code)

	admin := learningPathRouter(t, db, "platform-admin", asAdministrator)
	w := callTemplates(t, admin, http.MethodPost, "/learning-paths", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created models.LearningPath
	require.NoError(t, db.First(&created, "title = ?", "Mine").Error)
	assert.Equal(t, "platform-admin", created.CreatedByID)
	assert.Equal(t, []uuid.UUID{lab.ID}, created.ScenarioIDs)
	assert.Equal(t, http.StatusNoContent, callTemplates(t, admin, http.MethodDelete, "/learning-paths/"+path.ID.String(), nil).Code)
}

// A lab is on a path once: its rank would not say where the learner stands.
func TestLearningPathWrite_ALabTwiceRefused(t *testing.T) {
	db := freshTestDB(t)
	first, second := publicLab(t, db, "first"), publicLab(t, db, "second")
	admin := learningPathRouter(t, db, "platform-admin", asAdministrator)

	w := callTemplates(t, admin, http.MethodPost, "/learning-paths", map[string]any{"title": "Twice", "is_public": true,
		"scenario_ids": []uuid.UUID{first.ID, second.ID, first.ID}})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var count int64
	require.NoError(t, db.Model(&models.LearningPath{}).Count(&count).Error)
	assert.Zero(t, count)
}

// A public path is for every paying member, so it holds public catalogue labs
// only: a private lab, an organization's or one that does not exist is
// refused.
func TestLearningPathWrite_PublicPathRefusesLabsOutsideThePublicCatalogue(t *testing.T) {
	db := freshTestDB(t)
	public := publicLab(t, db, "public")
	private := publicLab(t, db, "private")
	require.NoError(t, db.Model(&private).Update("is_public", false).Error)
	admin := learningPathRouter(t, db, "platform-admin", asAdministrator)

	for name, lab := range map[string]uuid.UUID{"a private lab": private.ID, "an unknown lab": uuid.New()} {
		w := callTemplates(t, admin, http.MethodPost, "/learning-paths", map[string]any{"title": "Public", "is_public": true,
			"scenario_ids": []uuid.UUID{public.ID, lab}})
		assert.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", name, w.Body.String())
	}
	w := callTemplates(t, admin, http.MethodPost, "/learning-paths", map[string]any{"title": "Draft", "scenario_ids": []uuid.UUID{public.ID, private.ID}})
	assert.Equal(t, http.StatusCreated, w.Code, "a path that is not public may hold a private lab: %s", w.Body.String())
}

// An edit is checked as the path it leaves: making a path public checks the
// labs it already holds, and new labs on a public path are checked too.
func TestLearningPathEdit_CheckedAsThePathItLeaves(t *testing.T) {
	db := freshTestDB(t)
	public := publicLab(t, db, "public")
	private := publicLab(t, db, "private")
	require.NoError(t, db.Model(&private).Update("is_public", false).Error)
	draft := seedLearningPath(t, db, models.LearningPath{Title: "Draft", ScenarioIDs: []uuid.UUID{public.ID, private.ID}})
	published := seedLearningPath(t, db, models.LearningPath{Title: "Published", IsPublic: true, ScenarioIDs: []uuid.UUID{public.ID}})
	admin := learningPathRouter(t, db, "platform-admin", asAdministrator)

	w := callTemplates(t, admin, http.MethodPatch, "/learning-paths/"+draft.ID.String(), map[string]any{"is_public": true})
	assert.Equal(t, http.StatusBadRequest, w.Code, "a draft holding a private lab stays unpublished: %s", w.Body.String())
	w = callTemplates(t, admin, http.MethodPatch, "/learning-paths/"+published.ID.String(), map[string]any{"scenario_ids": []uuid.UUID{public.ID, private.ID}})
	assert.Equal(t, http.StatusBadRequest, w.Code, "a public path takes no private lab: %s", w.Body.String())
	w = callTemplates(t, admin, http.MethodPatch, "/learning-paths/"+published.ID.String(), map[string]any{"scenario_ids": []uuid.UUID{public.ID, public.ID}})
	assert.Equal(t, http.StatusBadRequest, w.Code, "nor a lab twice: %s", w.Body.String())

	w = callTemplates(t, admin, http.MethodPatch, "/learning-paths/"+published.ID.String(), map[string]any{"title": "Renamed", "locked_order": true})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var saved models.LearningPath
	require.NoError(t, db.First(&saved, "id = ?", published.ID).Error)
	assert.Equal(t, "Renamed", saved.Title)
	assert.True(t, saved.LockedOrder)
	assert.Equal(t, []uuid.UUID{public.ID}, saved.ScenarioIDs)
}

// A path holds at most MaxLabsOnPath labs: a longer one is a catalogue.
func TestLearningPathWrite_TooManyLabsRefused(t *testing.T) {
	db := freshTestDB(t)
	admin := learningPathRouter(t, db, "platform-admin", asAdministrator)
	labs := make([]uuid.UUID, models.MaxLabsOnPath+1)
	for i := range labs {
		labs[i] = uuid.New()
	}

	w := callTemplates(t, admin, http.MethodPost, "/learning-paths", map[string]any{"title": "Everything", "scenario_ids": labs})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "at most")
}

// An organization's path never becomes public, even by an edit.
func TestLearningPathEdit_OrganizationPathStaysPrivate(t *testing.T) {
	db := freshTestDB(t)
	school := createTestOrg(t, db, "school-owner")
	path := seedLearningPath(t, db, models.LearningPath{Title: "School path", OrganizationID: &school})
	admin := learningPathRouter(t, db, "platform-admin", asAdministrator)

	w := callTemplates(t, admin, http.MethodPatch, "/learning-paths/"+path.ID.String(), map[string]any{"is_public": true})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var saved models.LearningPath
	require.NoError(t, db.First(&saved, "id = ?", path.ID).Error)
	assert.False(t, saved.IsPublic)
}

// A path needs a title of at most 200 characters, on create and on edit.
func TestLearningPathWrite_TitleRequiredAndCapped(t *testing.T) {
	db := freshTestDB(t)
	path := seedLearningPath(t, db, models.LearningPath{Title: "Linux basics"})
	admin := learningPathRouter(t, db, "platform-admin", asAdministrator)
	tooLong := strings.Repeat("é", 201)

	for name, title := range map[string]string{"no title": " ", "a title too long": tooLong} {
		w := callTemplates(t, admin, http.MethodPost, "/learning-paths", map[string]any{"title": title})
		assert.Equal(t, http.StatusBadRequest, w.Code, "create, %s: %s", name, w.Body.String())
		w = callTemplates(t, admin, http.MethodPatch, "/learning-paths/"+path.ID.String(), map[string]any{"title": title})
		assert.Equal(t, http.StatusBadRequest, w.Code, "edit, %s: %s", name, w.Body.String())
	}
	w := callTemplates(t, admin, http.MethodPost, "/learning-paths", map[string]any{"title": strings.Repeat("é", 200)})
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

// An edit that touches neither the labs nor the publicity does not re-check
// the stored labs: a lab unpublished since stays on the path, dropped on read,
// and the title still changes.
func TestLearningPathEdit_RenameKeepsALabThatLeftTheCatalogue(t *testing.T) {
	db := freshTestDB(t)
	kept, unpublished := publicLab(t, db, "kept"), publicLab(t, db, "unpublished")
	path := seedLearningPath(t, db, models.LearningPath{Title: "Linux basics", IsPublic: true, ScenarioIDs: []uuid.UUID{kept.ID, unpublished.ID}})
	require.NoError(t, db.Model(&unpublished).Update("is_public", false).Error)
	admin := learningPathRouter(t, db, "platform-admin", asAdministrator)

	w := callTemplates(t, admin, http.MethodPatch, "/learning-paths/"+path.ID.String(), map[string]any{"title": "Renamed"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var saved models.LearningPath
	require.NoError(t, db.First(&saved, "id = ?", path.ID).Error)
	assert.Equal(t, "Renamed", saved.Title)
}

// A page of several paths, public and not, keeps each path's own order and
// drops from each the labs it no longer resolves: a private lab stays on a
// draft, an archived one leaves both.
func TestLearningPathRead_APageOfPathsKeepsEachOrderAndDropsItsUnresolvedLabs(t *testing.T) {
	db := freshTestDB(t)
	first, private, archived, last := publicLab(t, db, "first"), publicLab(t, db, "private"), publicLab(t, db, "archived"), publicLab(t, db, "last")
	require.NoError(t, db.Model(&private).Update("is_public", false).Error)
	require.NoError(t, db.Model(&archived).Update("archived_at", time.Now()).Error)
	seedLearningPath(t, db, models.LearningPath{Title: "Public", IsPublic: true, ScenarioIDs: []uuid.UUID{last.ID, private.ID, archived.ID, first.ID}})
	seedLearningPath(t, db, models.LearningPath{Title: "Draft", ScenarioIDs: []uuid.UUID{private.ID, first.ID, archived.ID, last.ID}})
	seedLearningPath(t, db, models.LearningPath{Title: "Empty", IsPublic: true})

	byTitle := map[string][]uuid.UUID{}
	for _, path := range listedPaths(t, learningPathRouter(t, db, "platform-admin", asAdministrator)) {
		byTitle[path.Title] = path.ScenarioIDs
	}
	assert.Equal(t, map[string][]uuid.UUID{
		"Public": {last.ID, first.ID},
		"Draft":  {private.ID, first.ID, last.ID},
		"Empty":  {},
	}, byTitle)
}
