package groups_tests

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	sqldb "soli/formations/src/db"

	ems "soli/formations/src/entityManagement/entityManagementService"
	controller "soli/formations/src/entityManagement/routes"
	groupRegistration "soli/formations/src/groups/entityRegistration"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
)

func readByIDAs(t *testing.T, db *gorm.DB, path, userID string, roles ...string) *httptest.ResponseRecorder {
	t.Helper()
	// The rows' permissions ask their rules, which read the framework's database.
	previousDB := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = previousDB })
	generic := controller.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
	})
	router.GET("/api/v1/group-members", generic.GetEntities)
	router.GET("/api/v1/group-members/:id", generic.GetEntity)
	router.GET("/api/v1/class-groups/:id", generic.GetEntity)
	router.GET("/api/v1/class-groups", generic.GetEntities)
	recorder := httptest.NewRecorder()
	request, err := http.NewRequest(http.MethodGet, path, nil)
	require.NoError(t, err)
	router.ServeHTTP(recorder, request)
	return recorder
}

// registerClassEntities swaps in a registry holding the class and member
// registrations only, restored on cleanup.
func registerClassEntities(t *testing.T) {
	t.Helper()
	// The member converter looks the user up; unreachable just leaves the name out.
	casdoorsdk.InitConfig("http://localhost:0", "dummy", "dummy", "dummy", "dummy", "dummy")
	original := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = original })
	groupRegistration.RegisterGroup(ems.GlobalEntityRegistrationService)
	groupRegistration.RegisterGroupMember(ems.GlobalEntityRegistrationService)
}

func TestClassAndMember_ReadByID_FollowTheListRule(t *testing.T) {
	registerClassEntities(t)

	db := setupGroupMemberVisibilityDB(t)
	orgOne, orgOther, groupID := seedFixture(t, db)
	addOrgMember(t, db, orgOne, "orgManager", orgModels.OrgRoleManager)
	addOrgMember(t, db, orgOne, "plainOrgMember", orgModels.OrgRoleMember)
	addOrgMember(t, db, orgOther, "otherOrgOwner", orgModels.OrgRoleOwner)

	var student groupModels.GroupMember
	require.NoError(t, db.First(&student, "user_id = ?", "userStudent2").Error)

	for _, path := range []string{
		"/api/v1/group-members/" + student.ID.String(),
		"/api/v1/class-groups/" + groupID.String(),
	} {
		for _, caller := range []string{"userStudent1", "orgManager"} {
			assert.Equal(t, http.StatusOK, readByIDAs(t, db, path, caller, "member").Code, "%s reading %s", caller, path)
		}
		for _, caller := range []string{"plainOrgMember", "otherOrgOwner", "stranger"} {
			response := readByIDAs(t, db, path, caller, "member")
			assert.Equal(t, http.StatusNotFound, response.Code, "%s reading %s", caller, path)
			assert.NotContains(t, response.Body.String(), "userStudent")
		}
		assert.Equal(t, http.StatusOK, readByIDAs(t, db, path, "platform-admin", "administrator").Code)
	}

	assert.Equal(t, http.StatusNotFound, readByIDAs(t, db, "/api/v1/group-members/"+uuid.NewString(), "userStudent1", "member").Code)
}

// One read rule for the list and GET /:id: a caller with no user id reads no
// class, in the list as by id.
func TestClassList_CallerWithoutUserID_ReadsNoClass(t *testing.T) {
	registerClassEntities(t)
	db := setupGroupMemberVisibilityDB(t)
	_, _, groupID := seedFixture(t, db)

	assert.Equal(t, http.StatusNotFound, readByIDAs(t, db, "/api/v1/class-groups/"+groupID.String(), "", "member").Code)
	for _, path := range []string{"/api/v1/class-groups", "/api/v1/class-groups?cursor="} {
		assert.NotContains(t, readByIDAs(t, db, path, "", "member").Body.String(), "GroupG", path)
	}
}

// readScopeFor requires every rule an entity declares: with membership and an
// owner read scope both on the class, only a caller who is a member and the
// owner reads it, by id as in the list.
func TestClassRead_MembershipAndOwnerRule_BothRequired(t *testing.T) {
	registerClassEntities(t)
	ems.GlobalEntityRegistrationService.RegisterOwnershipConfig("ClassGroup", &access.OwnershipConfig{OwnerField: "OwnerUserID", Operations: []string{"read"}, AdminBypass: true})
	db := setupGroupMemberVisibilityDB(t)
	_, _, groupID := seedFixture(t, db)
	class := "/api/v1/class-groups/" + groupID.String()

	for _, caller := range []string{"userStudent1", "userTeacher"} { // a member who does not own it, the owner who is not a member
		assert.Equal(t, http.StatusNotFound, readByIDAs(t, db, class, caller, "member").Code, caller)
		assert.NotContains(t, readByIDAs(t, db, "/api/v1/class-groups", caller, "member").Body.String(), "GroupG", caller)
	}

	require.NoError(t, db.Model(&groupModels.ClassGroup{}).Where("id = ?", groupID).Update("owner_user_id", "userStudent1").Error)
	assert.Equal(t, http.StatusOK, readByIDAs(t, db, class, "userStudent1", "member").Code)
	assert.Contains(t, readByIDAs(t, db, "/api/v1/class-groups", "userStudent1", "member").Body.String(), "GroupG")
}
