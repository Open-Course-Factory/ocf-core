package configuration_tests

import (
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
	"soli/formations/src/configuration/models"
	"soli/formations/src/configuration/repositories"
	"soli/formations/src/configuration/routes/featureRoutes"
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
