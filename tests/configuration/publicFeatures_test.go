package configuration_tests

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/mocks"
	entityRegistration "soli/formations/src/configuration/entityRegistration"
	"soli/formations/src/configuration/models"
	"soli/formations/src/configuration/repositories"
	"soli/formations/src/configuration/routes/featureRoutes"
	"soli/formations/src/configuration/services"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	controller "soli/formations/src/entityManagement/routes"
)

type publicFeature struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
}

// newPublicFeaturesServer mounts the real public-features route, its
// declaration and the Layer 2 middleware, with no authentication at all: the
// route must answer a visitor who has no token.
func newPublicFeaturesServer(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Feature{}))

	access.RouteRegistry.Reset()
	access.ResetEnforcers()
	t.Cleanup(func() {
		access.RouteRegistry.Reset()
		access.ResetEnforcers()
	})
	featureRoutes.RegisterPublicFeaturePermissions(mocks.NewMockEnforcer())
	access.RegisterBuiltinEnforcers(nil, nil)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	api := router.Group("/api/v1", access.Layer2Enforcement())
	featureRoutes.MountPublicFeatureRoutes(api, featureRoutes.NewPublicFeatureController(repositories.NewFeatureRepository(db)))
	return router, db
}

func getPublicFeatures(t *testing.T, router *gin.Engine) map[string]bool {
	t.Helper()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/public-features", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got []publicFeature
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	flags := map[string]bool{}
	for _, f := range got {
		flags[f.Key] = f.Enabled
	}
	return flags
}

func TestPublicFeatures_AnonymousEnabledAndPublic_IsOn(t *testing.T) {
	router, db := newPublicFeaturesServer(t)
	require.NoError(t, db.Create(&models.Feature{Key: "labs", Name: "Labs", Enabled: true, Public: true}).Error)

	assert.Equal(t, map[string]bool{"labs": true}, getPublicFeatures(t, router))
}

func TestPublicFeatures_EnabledButNotPublic_IsOff(t *testing.T) {
	router, db := newPublicFeaturesServer(t)
	require.NoError(t, db.Create(&models.Feature{Key: "labs", Name: "Labs", Enabled: true}).Error)

	assert.Equal(t, map[string]bool{"labs": false}, getPublicFeatures(t, router))
}

func TestPublicFeatures_PublicButDisabled_IsOff(t *testing.T) {
	router, db := newPublicFeaturesServer(t)
	require.NoError(t, db.Create(&models.Feature{Key: "labs", Name: "Labs", Public: true}).Error)

	assert.Equal(t, map[string]bool{"labs": false}, getPublicFeatures(t, router))
}

// Rows that existed before the column was added hold NULL there: they must
// read as not public, not break the endpoint.
func TestPublicFeatures_RowFromBeforeTheColumn_IsOff(t *testing.T) {
	router, db := newPublicFeaturesServer(t)
	require.NoError(t, db.Exec(`INSERT INTO features (id, key, name, enabled, public) VALUES ('00000000-0000-0000-0000-000000000001', 'labs', 'Labs', true, NULL)`).Error)

	assert.Equal(t, map[string]bool{"labs": false}, getPublicFeatures(t, router))
}

func TestPublicFeatures_NoFeatures_ReturnsEmptyArray(t *testing.T) {
	router, _ := newPublicFeaturesServer(t)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/public-features", nil))

	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `[]`, w.Body.String(), "the front expects an array, never null")
}

// patchFeature drives the generic PATCH /features/:id handler with the real
// Feature registration. Who may PATCH is Layer 1's job, pinned by
// feature_authorization_test.go; this checks what the administrator's write
// stores.
func patchFeature(t *testing.T, db *gorm.DB, id, body string) {
	t.Helper()
	prevSvc, prevHooks := ems.GlobalEntityRegistrationService, hooks.GlobalHookRegistry
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry = hooks.NewHookRegistry()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService, hooks.GlobalHookRegistry = prevSvc, prevHooks })
	entityRegistration.RegisterFeature(ems.GlobalEntityRegistrationService)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	gc := controller.NewGenericController(db, nil)
	r.PATCH("/api/v1/features/:id", func(c *gin.Context) { gc.EditEntity(c) })
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/features/"+id, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

func reloadFeature(t *testing.T, db *gorm.DB, key string) models.Feature {
	t.Helper()
	var f models.Feature
	require.NoError(t, db.Where("key = ?", key).First(&f).Error)
	return f
}

func TestFeaturePatch_AdministratorSetsPublic_IsStored(t *testing.T) {
	_, db := newPublicFeaturesServer(t)
	feature := models.Feature{Key: "labs", Name: "Labs", Enabled: true}
	require.NoError(t, db.Create(&feature).Error)

	patchFeature(t, db, feature.ID.String(), `{"public": true}`)

	assert.True(t, reloadFeature(t, db, "labs").Public)
}

func TestFeaturePatch_WithoutPublic_KeepsIt(t *testing.T) {
	_, db := newPublicFeaturesServer(t)
	feature := models.Feature{Key: "labs", Name: "Labs", Enabled: true, Public: true}
	require.NoError(t, db.Create(&feature).Error)

	patchFeature(t, db, feature.ID.String(), `{"enabled": false}`)

	got := reloadFeature(t, db, "labs")
	assert.False(t, got.Enabled)
	assert.True(t, got.Public, "a PATCH that does not mention public must leave it alone")
}

func TestFeatureSeed_DeclaredPublic_IsSeededPublic(t *testing.T) {
	_, db := newPublicFeaturesServer(t)
	prev := services.GlobalFeatureRegistry
	t.Cleanup(func() { services.GlobalFeatureRegistry = prev })
	services.InitFeatureRegistry(db)
	registry := services.GlobalFeatureRegistry
	registry.RegisterFeature(models.FeatureDefinition{Key: "labs", Name: "Labs", Enabled: true, Public: true})
	registry.RegisterFeature(models.FeatureDefinition{Key: "courses", Name: "Courses", Enabled: true})

	registry.SeedRegisteredFeatures()

	assert.True(t, reloadFeature(t, db, "labs").Public)
	assert.False(t, reloadFeature(t, db, "courses").Public, "a flag is not public unless its module says so")
}
