package scenarios_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/mocks"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementController "soli/formations/src/entityManagement/routes"
	"soli/formations/src/initialization"
	"soli/formations/src/scenarios/models"
)

// readAsOnProductionRegistry serves the generic reads of routes, as userID,
// with every production entity registered: a lab's default includes reach
// entities that a partial registry leaves without rules.
func readAsOnProductionRegistry(t *testing.T, db *gorm.DB, userID string, path string, routes ...string) *httptest.ResponseRecorder {
	t.Helper()
	originalRegistry, originalEnforcer, originalDB := ems.GlobalEntityRegistrationService, casdoor.Enforcer, sqldb.DB
	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService, casdoor.Enforcer, sqldb.DB = originalRegistry, originalEnforcer, originalDB
	})
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	casdoor.Enforcer = mocks.NewMockEnforcer()
	sqldb.DB = db
	initialization.RegisterEntities()

	generic := entityManagementController.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	api := router.Group("/api/v1", func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
	})
	for _, route := range routes {
		api.GET(route, generic.GetEntities)
		api.GET(route+"/:id", generic.GetEntity)
	}
	recorder := httptest.NewRecorder()
	request, err := http.NewRequest(http.MethodGet, path, nil)
	require.NoError(t, err)
	router.ServeHTTP(recorder, request)
	return recorder
}

func catalogueLab(t *testing.T, db *gorm.DB, name string) *models.Scenario {
	t.Helper()
	lab := buildLeakyScenario(t, db, name, "catalogue-author", nil)
	require.NoError(t, db.Model(&models.Scenario{}).Where("id = ?", lab.ID).Update("is_public", true).Error)
	return lab
}

// A lab's machines preload their machine template by default, and the lab's
// converter needs it: the include keeps it whole (#698 review).
func TestLabInclude_MemberReadsCatalogueLab_SeesIt(t *testing.T) {
	db := freshTestDB(t)
	lab := catalogueLab(t, db, "include-catalogue-lab")
	for _, path := range []string{"/api/v1/scenarios/" + lab.ID.String(), "/api/v1/scenarios", "/api/v1/scenarios?cursor="} {
		response := readAsOnProductionRegistry(t, db, "include-outsider", path, "/scenarios")
		assert.Equal(t, http.StatusOK, response.Code, path)
		assert.Contains(t, response.Body.String(), "include-catalogue-lab", path)
	}
}

func TestLabInclude_TeacherLibrary_ListsOwnAndCatalogueLabs(t *testing.T) {
	db := freshTestDB(t)
	org := makeOrgWithMember(t, db, "include-teacher", "", "")
	buildLeakyScenario(t, db, "include-own-lab", "include-teacher", &org)
	catalogueLab(t, db, "include-catalogue-lab")

	response := readAsOnProductionRegistry(t, db, "include-teacher", "/api/v1/scenarios", "/scenarios")
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), "include-own-lab")
	assert.Contains(t, response.Body.String(), "include-catalogue-lab")
}

func TestLabInclude_AssignmentList_ShowsTheAssignedCatalogueLab(t *testing.T) {
	db := freshTestDB(t)
	lab := catalogueLab(t, db, "include-assigned-lab")
	groupID := makeGroupWithOwner(t, db, "include-teacher")
	assignment := &models.ScenarioAssignment{ScenarioID: lab.ID, Scope: "group", GroupID: &groupID, CreatedByID: "include-teacher", IsActive: true}
	require.NoError(t, db.Create(assignment).Error)

	response := readAsOnProductionRegistry(t, db, "include-teacher", "/api/v1/scenario-assignments", "/scenario-assignments")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), assignment.ID.String())
}
