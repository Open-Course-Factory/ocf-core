package authorization_tests

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/swagger"
)

// TestGenericPatch_NonObjectBody_Rejected400 sends every generic PATCH route a
// body that is valid JSON but not an object. A `null` body used to decode to a
// zero DTO and blank the whole row with a 204. The table does not even exist
// here: the body must be refused before the handler reaches the database.
func TestGenericPatch_NonObjectBody_Rejected400(t *testing.T) {
	bootProductionEntitiesAndHooks(t)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	asAdministrator := func(c *gin.Context) {
		c.Set("userId", "admin-1")
		c.Set("userRoles", []string{"administrator"})
		c.Next()
	}
	swagger.NewSwaggerRouteGenerator(db).RegisterDocumentedRoutes(engine.Group("/api/v1"), asAdministrator, asAdministrator)

	var patchable []string
	for name, config := range ems.GlobalEntityRegistrationService.GetAllSwaggerConfigs() {
		// The UsageMetrics routes resolve the entity name from the path, which
		// singularizes to "UsageMetric": every request there fails with 500
		// before reading the body. Separate bug.
		if config.Update != nil && name != "UsageMetrics" {
			patchable = append(patchable, name)
		}
	}
	sort.Strings(patchable)
	require.NotEmpty(t, patchable)

	for _, name := range patchable {
		for _, body := range []string{`null`, `[]`, `"text"`, `42`} {
			path := "/api/v1" + ems.ResourceBasePath(name) + "/" + uuid.NewString()
			req := httptest.NewRequest(http.MethodPatch, path, bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code, "%s PATCH %s: %s", name, body, w.Body.String())
		}
	}
}
