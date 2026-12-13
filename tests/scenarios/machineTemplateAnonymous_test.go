package scenarios_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/swagger"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
)

// The template routes need a login: a template's setup script may hold the
// answers to the labs on it, and its read rule admits members only.
func TestMachineTemplateRoutes_Anonymous_Unauthorized(t *testing.T) {
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterMachineTemplate(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	originalEnforcer := casdoor.Enforcer
	casdoor.Enforcer = authMocks.NewMockEnforcer()
	t.Cleanup(func() { casdoor.Enforcer = originalEnforcer })

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	login := func(c *gin.Context) { c.AbortWithStatus(http.StatusUnauthorized) } // no token
	identify := func(c *gin.Context) { c.Next() }
	swagger.NewSwaggerRouteGenerator(nil).RegisterDocumentedRoutes(engine.Group("/api/v1"), login, identify)

	for _, path := range []string{"/api/v1/machine-templates", "/api/v1/machine-templates/" + uuid.NewString()} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusUnauthorized, w.Code, path)
	}
}
