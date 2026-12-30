package organizations_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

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

// listMemberUsers runs GET /organization-members?query as actor and returns
// the user ids of the rows of orgID it lists.
func listMemberUsers(t *testing.T, db *gorm.DB, actor string, orgID uuid.UUID, query string) []string {
	t.Helper()
	prev := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	orgRegistration.RegisterOrganizationMember(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = prev })

	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", actor); c.Set("userRoles", platformMember); c.Next() })
	router.GET("/api/v1/organization-members", controller.NewGenericController(db, nil).GetEntities)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/organization-members?"+query, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var page struct {
		Data []struct {
			OrganizationID uuid.UUID `json:"organization_id"`
			UserID         string    `json:"user_id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	users := []string{}
	for _, row := range page.Data {
		if row.OrganizationID == orgID {
			users = append(users, row.UserID)
		}
	}
	slices.Sort(users)
	return users
}

// seedMemberListWorld is the generic-writes organization with student-1
// offboarded and student-2 plainly deactivated.
func seedMemberListWorld(t *testing.T) (*gorm.DB, uuid.UUID) {
	t.Helper()
	db, orgID := seedGenericWritesOrg(t)
	markOffboarded(t, db, orgID, "student-1")
	seedMember(t, db, orgID, "student-2", models.OrgRoleMember)
	require.NoError(t, db.Model(&models.OrganizationMember{}).
		Where("organization_id = ? AND user_id = ?", orgID, "student-2").Update("is_active", false).Error)
	return db, orgID
}

// An offboarded row stays listed, with its scheduled erasure, until erased.
func TestOrgMemberGenericList_OffboardedRow_ListedByDefault(t *testing.T) {
	db, orgID := seedMemberListWorld(t)
	assert.Contains(t, listMemberUsers(t, db, "manager-1", orgID, ""), "student-1")
}

// The generic list hides plainly deactivated rows by default, as GET
// /organizations/:id/members does.
func TestOrgMemberGenericList_DeactivatedRow_HiddenByDefault(t *testing.T) {
	db, orgID := seedMemberListWorld(t)
	assert.NotContains(t, listMemberUsers(t, db, "manager-1", orgID, ""), "student-2")
}

func TestOrgMemberGenericList_IncludeInactive_ListsTheDeactivatedRowToAManager(t *testing.T) {
	db, orgID := seedMemberListWorld(t)
	assert.Contains(t, listMemberUsers(t, db, "manager-1", orgID, "include_inactive=true"), "student-2")
}

// The read rule decides who reads inactive rows: the parameter shows nothing
// more to a teacher.
func TestOrgMemberGenericList_IncludeInactive_ShowsNothingMoreToATeacher(t *testing.T) {
	db, orgID := seedMemberListWorld(t)
	assert.Equal(t, listMemberUsers(t, db, "teacher-1", orgID, ""), listMemberUsers(t, db, "teacher-1", orgID, "include_inactive=true"))
}

// GET /organizations/:id/members applies the same rule, from the same parameter.
func TestOrgMembersRoute_DeactivatedRow_HiddenByDefault(t *testing.T) {
	db, orgID := seedMemberListWorld(t)
	assert.NotContains(t, listOrganizationMembersQueryAs(t, db, orgID, "", "manager-1", "member"), "student-2")
}

func TestOrgMembersRoute_IncludeInactive_ListsTheDeactivatedRowToAManager(t *testing.T) {
	db, orgID := seedMemberListWorld(t)
	assert.Contains(t, listOrganizationMembersQueryAs(t, db, orgID, "include_inactive=true", "manager-1", "member"), "student-2")
}
