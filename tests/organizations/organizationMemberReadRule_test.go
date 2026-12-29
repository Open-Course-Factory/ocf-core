package organizations_tests

// Who reads an organization's member rows (GDPR data minimisation): a learner
// reads their own row and the people to contact (the active owner and
// managers), a trainer the current members, a manager every row, former
// members included. One rule for the list, GET /:id, the Members include and
// GET /organizations/:id/members.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	controller "soli/formations/src/entityManagement/routes"
	orgRegistration "soli/formations/src/organizations/entityRegistration"
	"soli/formations/src/organizations/models"
)

// seedMemberReadOrg is an organization with one member per role, a classmate
// and a former learner, beside another organization where the teacher is a
// plain learner.
func seedMemberReadOrg(t *testing.T) (*gorm.DB, uuid.UUID, uuid.UUID) {
	t.Helper()
	db := newOrgRoleCapDB(t)
	orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{
		"owner-1":     models.OrgRoleOwner,
		"manager-1":   models.OrgRoleManager,
		"teacher-1":   models.OrganizationMemberRole(access.RoleTeacher),
		"learner-1":   models.OrgRoleMember,
		"classmate-1": models.OrgRoleMember,
		"former-1":    models.OrgRoleMember,
	})
	markOffboarded(t, db, orgID, "former-1")

	otherID := uuid.New()
	other := &models.Organization{Name: "OtherOrg", DisplayName: "Other Org", OwnerUserID: "other-owner", OrganizationType: models.OrgTypeTeam, MaxGroups: 10, MaxMembers: 10, IsActive: true}
	other.ID = otherID
	require.NoError(t, db.Omit("Metadata", "OwnerIDs", "Members", "Groups").Create(other).Error)
	for userID, role := range map[string]models.OrganizationMemberRole{"other-owner": models.OrgRoleOwner, "teacher-1": models.OrgRoleMember, "other-learner": models.OrgRoleMember} {
		require.NoError(t, db.Omit("Metadata").Create(&models.OrganizationMember{OrganizationID: otherID, UserID: userID, Role: role, IsActive: true}).Error)
	}
	return db, orgID, otherID
}

// readMembersAs serves the real generic reads of the member rows for caller.
func readMembersAs(t *testing.T, db *gorm.DB, path, caller string, roles ...string) *httptest.ResponseRecorder {
	t.Helper()
	original := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = original })
	orgRegistration.RegisterOrganization(ems.GlobalEntityRegistrationService)
	orgRegistration.RegisterOrganizationMember(ems.GlobalEntityRegistrationService)

	generic := controller.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", caller); c.Set("userRoles", roles) })
	router.GET("/api/v1/organization-members", generic.GetEntities)
	router.GET("/api/v1/organization-members/:id", generic.GetEntity)
	router.GET("/api/v1/organizations/:id", generic.GetEntity)
	recorder := httptest.NewRecorder()
	request, err := http.NewRequest(http.MethodGet, path, nil)
	require.NoError(t, err)
	router.ServeHTTP(recorder, request)
	return recorder
}

// memberUserIDsOf lists the user_id of the member rows of orgID in a list
// response.
func memberUserIDsOf(t *testing.T, recorder *httptest.ResponseRecorder, orgID uuid.UUID) []string {
	t.Helper()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var page struct {
		Data []struct {
			OrganizationID uuid.UUID `json:"organization_id"`
			UserID         string    `json:"user_id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &page), recorder.Body.String())
	var userIDs []string
	for _, row := range page.Data {
		if row.OrganizationID == orgID {
			userIDs = append(userIDs, row.UserID)
		}
	}
	return userIDs
}

func TestOrganizationMemberList_Learner_ReadsOwnRowAndContactsOnly(t *testing.T) {
	db, orgID, _ := seedMemberReadOrg(t)

	listed := memberUserIDsOf(t, readMembersAs(t, db, "/api/v1/organization-members", "learner-1", "member"), orgID)

	assert.ElementsMatch(t, []string{"learner-1", "owner-1", "manager-1"}, listed)
}
