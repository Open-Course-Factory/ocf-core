package organizations_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	controller "soli/formations/src/entityManagement/routes"
	orgRegistration "soli/formations/src/organizations/entityRegistration"
	"soli/formations/src/organizations/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// readOrgMemberCount runs GET /organizations/:id?query as actor and returns
// its member_count.
func readOrgMemberCount(t *testing.T, db *gorm.DB, actor string, orgID uuid.UUID, query string) int {
	t.Helper()
	prevRegistry, prevDB := ems.GlobalEntityRegistrationService, sqldb.DB
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	orgRegistration.RegisterOrganization(ems.GlobalEntityRegistrationService)
	orgRegistration.RegisterOrganizationMember(ems.GlobalEntityRegistrationService)
	sqldb.DB = db
	t.Cleanup(func() { ems.GlobalEntityRegistrationService, sqldb.DB = prevRegistry, prevDB })

	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", actor); c.Set("userRoles", platformMember); c.Next() })
	router.GET("/api/v1/organizations/:id", controller.NewGenericController(db, nil).GetEntity)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/organizations/"+orgID.String()+"?"+query, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var org struct {
		MemberCount *int `json:"member_count"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &org))
	require.NotNil(t, org.MemberCount, rec.Body.String())
	return *org.MemberCount
}

// seedMemberCountWorld is the generic-writes organization (owner, two
// managers, a teacher, three plain members) with admin-1 offboarded: six
// active rows; a learner reads their own row and the four staff rows.
func seedMemberCountWorld(t *testing.T) (*gorm.DB, uuid.UUID) {
	t.Helper()
	db, orgID := seedGenericWritesOrg(t)
	markOffboarded(t, db, orgID, "admin-1")
	seedMember(t, db, orgID, "student-2", models.OrgRoleMember)
	return db, orgID
}

// member_count is the number of active members the caller may read: the
// offboarded row does not count.
func TestOrganizationMemberCount_Manager_CountsTheActiveRows(t *testing.T) {
	db, orgID := seedMemberCountWorld(t)
	assert.Equal(t, 6, readOrgMemberCount(t, db, "manager-1", orgID, ""))
}

// The same with the members included: the offboarded row is in the array,
// not in the count.
func TestOrganizationMemberCount_ManagerWithTheMembersInclude_CountsTheActiveRows(t *testing.T) {
	db, orgID := seedMemberCountWorld(t)
	assert.Equal(t, 6, readOrgMemberCount(t, db, "manager-1", orgID, "include=Members"))
}

// A learner counts the rows they read, not every active member.
func TestOrganizationMemberCount_Learner_CountsTheRowsTheyRead(t *testing.T) {
	db, orgID := seedMemberCountWorld(t)
	assert.Equal(t, 5, readOrgMemberCount(t, db, "student-1", orgID, ""))
}

func TestOrganizationMemberCount_LearnerWithTheMembersInclude_CountsTheRowsTheyRead(t *testing.T) {
	db, orgID := seedMemberCountWorld(t)
	assert.Equal(t, 5, readOrgMemberCount(t, db, "student-1", orgID, "include=Members"))
}
