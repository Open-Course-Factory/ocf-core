package groups_tests

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	ems "soli/formations/src/entityManagement/entityManagementService"
	controller "soli/formations/src/entityManagement/routes"
	groupRegistration "soli/formations/src/groups/entityRegistration"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
)

// nestClassUnderParent makes class childID a child of a new class "ParentClass"
// in the same organization, with "parentStudent" as its only member.
func nestClassUnderParent(t *testing.T, db *gorm.DB, orgID, childID uuid.UUID) uuid.UUID {
	t.Helper()
	parent := &groupModels.ClassGroup{Name: "ParentClass", DisplayName: "Parent Class", OwnerUserID: "userTeacher", OrganizationID: &orgID, MaxMembers: 50}
	require.NoError(t, db.Omit("Metadata", "Members", "SubGroups", "ParentGroup").Create(parent).Error)
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
		GroupID: parent.ID, UserID: "parentStudent", Role: groupModels.GroupMemberRoleMember, JoinedAt: time.Now(), IsActive: true,
	}).Error)
	require.NoError(t, db.Model(&groupModels.ClassGroup{}).Where("id = ?", childID).Update("parent_group_id", parent.ID).Error)
	return parent.ID
}

func listClassesAs(t *testing.T, db *gorm.DB, query, userID string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
	})
	router.GET("/api/v1/class-groups", controller.NewGenericController(db, nil).GetEntities)
	recorder := httptest.NewRecorder()
	request, err := http.NewRequest(http.MethodGet, "/api/v1/class-groups"+query, nil)
	require.NoError(t, err)
	router.ServeHTTP(recorder, request)
	return recorder
}

// #698: an include must not show a class, or its members, that the caller's
// direct GET of that class refuses.
func TestClassInclude_RelatedClassOutsideReadRule_IsNotShown(t *testing.T) {
	casdoorsdk.InitConfig("http://localhost:0", "dummy", "dummy", "dummy", "dummy", "dummy")
	original := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = original })
	groupRegistration.RegisterGroup(ems.GlobalEntityRegistrationService)
	groupRegistration.RegisterGroupMember(ems.GlobalEntityRegistrationService)

	db := setupGroupMemberVisibilityDB(t)
	orgOne, _, childID := seedFixture(t, db)
	addOrgMember(t, db, orgOne, "orgManager", orgModels.OrgRoleManager)
	parentID := nestClassUnderParent(t, db, orgOne, childID)
	child, parent := "/api/v1/class-groups/"+childID.String(), "/api/v1/class-groups/"+parentID.String()

	require.Equal(t, http.StatusNotFound, readByIDAs(t, db, parent, "userStudent1", "member").Code)
	for _, path := range []string{child + "?include=ParentGroup.Members", child + "?include=*"} {
		response := readByIDAs(t, db, path, "userStudent1", "member")
		require.Equal(t, http.StatusOK, response.Code, path)
		assert.NotContains(t, response.Body.String(), "ParentClass", path)
		assert.NotContains(t, response.Body.String(), "parentStudent", path)
	}

	for _, query := range []string{"?include=ParentGroup.Members", "?include=ParentGroup.Members&cursor="} {
		response := listClassesAs(t, db, query, "userStudent1")
		require.Equal(t, http.StatusOK, response.Code, query)
		assert.Contains(t, response.Body.String(), "userStudent2", "%s: the student still sees their own class's members", query)
		assert.NotContains(t, response.Body.String(), "parentStudent", query)
	}

	require.Equal(t, http.StatusNotFound, readByIDAs(t, db, child, "parentStudent", "member").Code)
	response := readByIDAs(t, db, parent+"?include=SubGroups.Members", "parentStudent", "member")
	require.Equal(t, http.StatusOK, response.Code)
	assert.NotContains(t, response.Body.String(), "userStudent")

	for _, caller := range [][]string{{"orgManager", "member"}, {"platform-admin", "administrator"}} {
		admitted := readByIDAs(t, db, child+"?include=ParentGroup.Members", caller[0], caller[1])
		require.Equal(t, http.StatusOK, admitted.Code)
		assert.Contains(t, admitted.Body.String(), "parentStudent", "%s may read the parent class", caller[0])
	}
}
