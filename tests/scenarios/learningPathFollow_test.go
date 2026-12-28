package scenarios_test

// Following a learning path (#713): a member's own record that they create,
// list and delete themselves, only for a path they may read.

import (
	"encoding/json"
	"net/http"
	"testing"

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
	entityManagementController "soli/formations/src/entityManagement/routes"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

// followRouter serves the generic follow routes as userID calls them, with the
// production registration and hooks and Casbin out of the way.
func followRouter(t *testing.T, db *gorm.DB, userID string, roles []string) *gin.Engine {
	t.Helper()
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterLearningPathFollow(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	originalDB := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = originalDB })
	followHooks := []hooks.Hook{hooks.NewRuleHook("LearningPathFollow", *ems.GlobalEntityRegistrationService.GetDeclaredAccess("LearningPathFollow"))}
	for _, hook := range append(followHooks, scenarioHooks.NewLearningPathFollowHooks(db)...) {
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
	api.GET("/learning-path-follows", gen.GetEntities)
	api.GET("/learning-path-follows/:id", gen.GetEntity)
	api.POST("/learning-path-follows", gen.AddEntity)
	api.DELETE("/learning-path-follows/:id", func(c *gin.Context) { gen.DeleteEntity(c, true) })
	return r
}

func follow(t *testing.T, r *gin.Engine, pathID uuid.UUID) (int, uuid.UUID) {
	t.Helper()
	w := callTemplates(t, r, http.MethodPost, "/learning-path-follows", map[string]any{"learning_path_id": pathID})
	var created struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	return w.Code, created.ID
}

func followedPathIDs(t *testing.T, r *gin.Engine) []uuid.UUID {
	t.Helper()
	w := callTemplates(t, r, http.MethodGet, "/learning-path-follows", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []struct {
			LearningPathID uuid.UUID `json:"learning_path_id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	ids := []uuid.UUID{}
	for _, row := range page.Data {
		ids = append(ids, row.LearningPathID)
	}
	return ids
}

// A member follows a path, lists it among theirs, unfollows it and may follow
// it again; following it twice at once is a conflict.
func TestLearningPathFollow_FollowUnfollowFollowAgain(t *testing.T) {
	db := freshTestDB(t)
	path := seedLearningPath(t, db, models.LearningPath{Title: "Linux basics", IsPublic: true})
	subscribeToPathsPlan(t, db, "solo-learner", true)
	r := followRouter(t, db, "solo-learner", asMember)

	code, followID := follow(t, r, path.ID)
	require.Equal(t, http.StatusCreated, code)
	var saved models.LearningPathFollow
	require.NoError(t, db.First(&saved, "id = ?", followID).Error)
	assert.Equal(t, "solo-learner", saved.UserID)
	assert.Equal(t, []uuid.UUID{path.ID}, followedPathIDs(t, r))
	code, _ = follow(t, r, path.ID)
	assert.Equal(t, http.StatusConflict, code, "already followed")

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, "/learning-path-follows/"+followID.String(), nil).Code)
	assert.Empty(t, followedPathIDs(t, r))
	code, _ = follow(t, r, path.ID)
	assert.Equal(t, http.StatusCreated, code, "a path unfollowed may be followed again")
}

// A member follows only a path they may read: not a public path on the free
// plan, not another organization's, not one that does not exist.
func TestLearningPathFollow_OnlyAReadablePath(t *testing.T) {
	db := freshTestDB(t)
	public := seedLearningPath(t, db, models.LearningPath{Title: "Linux basics", IsPublic: true})
	other := createTestOrg(t, db, "other-owner")
	theirs := seedLearningPath(t, db, models.LearningPath{Title: "Their path", OrganizationID: &other, SharedInOrg: true})
	subscribeToPathsPlan(t, db, "free-learner", false)
	subscribeToPathsPlan(t, db, "solo-learner", true)
	free, solo := followRouter(t, db, "free-learner", asMember), followRouter(t, db, "solo-learner", asMember)

	code, _ := follow(t, free, public.ID)
	assert.Equal(t, http.StatusForbidden, code, "the free plan follows no path")
	code, _ = follow(t, solo, theirs.ID)
	assert.Equal(t, http.StatusForbidden, code, "another organization's path")
	code, _ = follow(t, solo, uuid.New())
	assert.Equal(t, http.StatusForbidden, code, "a path that does not exist")
	var count int64
	require.NoError(t, db.Model(&models.LearningPathFollow{}).Count(&count).Error)
	assert.Zero(t, count)
}

// A follow is its member's: another member neither lists, reads nor deletes it.
func TestLearningPathFollow_SomeoneElsesStaysTheirs(t *testing.T) {
	db := freshTestDB(t)
	path := seedLearningPath(t, db, models.LearningPath{Title: "Linux basics", IsPublic: true})
	subscribeToPathsPlan(t, db, "solo-learner", true)
	subscribeToPathsPlan(t, db, "other-learner", true)
	code, followID := follow(t, followRouter(t, db, "solo-learner", asMember), path.ID)
	require.Equal(t, http.StatusCreated, code)
	other := followRouter(t, db, "other-learner", asMember)

	assert.Empty(t, followedPathIDs(t, other))
	assert.Equal(t, http.StatusNotFound, callTemplates(t, other, http.MethodGet, "/learning-path-follows/"+followID.String(), nil).Code)
	assert.NotEqual(t, http.StatusNoContent, callTemplates(t, other, http.MethodDelete, "/learning-path-follows/"+followID.String(), nil).Code)
	var kept models.LearningPathFollow
	require.NoError(t, db.First(&kept, "id = ?", followID).Error, "the follow is still there")
}
