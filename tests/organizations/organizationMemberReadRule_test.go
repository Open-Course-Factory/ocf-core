package organizations_tests

// Who reads an organization's member rows (GDPR data minimisation): a learner
// reads their own row and the organization's current staff (teacher and
// above: their trainers and the people to contact), a trainer the current
// members, a manager every row, former
// members included. One rule for the list, GET /:id, the Members include and
// GET /organizations/:id/members.

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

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
	orgController "soli/formations/src/organizations/controller"
	orgRegistration "soli/formations/src/organizations/entityRegistration"
	"soli/formations/src/organizations/models"
	orgServices "soli/formations/src/organizations/services"
)

// seedMemberReadOrg is an organization with one member per role, a classmate,
// a former learner, a former teacher and a learner who co-manages a class,
// beside another organization where the teacher is a plain learner.
func seedMemberReadOrg(t *testing.T) (*gorm.DB, uuid.UUID, uuid.UUID) {
	t.Helper()
	db := newOrgRoleCapDB(t)
	require.NoError(t, db.AutoMigrate(&groupModels.ClassGroup{}, &groupModels.GroupMember{}))
	orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{
		"owner-1":     models.OrgRoleOwner,
		"manager-1":   models.OrgRoleManager,
		"teacher-1":   models.OrganizationMemberRole(access.RoleTeacher),
		"learner-1":   models.OrgRoleMember,
		"classmate-1": models.OrgRoleMember,
		"former-1":    models.OrgRoleMember,
		"exteacher-1": models.OrganizationMemberRole(access.RoleTeacher),
		"comanager-1": models.OrgRoleMember,
	})
	markOffboarded(t, db, orgID, "former-1")
	markOffboarded(t, db, orgID, "exteacher-1")
	seedClass(t, db, orgID, "class-a", "teacher-1", map[string]groupModels.GroupMemberRole{
		"comanager-1": groupModels.GroupMemberRoleManager, "learner-1": groupModels.GroupMemberRoleMember,
	})
	seedClass(t, db, orgID, "class-b", "teacher-1", map[string]groupModels.GroupMemberRole{
		"classmate-1": groupModels.GroupMemberRoleMember, "former-1": groupModels.GroupMemberRoleMember,
	})

	otherID := uuid.New()
	other := &models.Organization{Name: "OtherOrg", DisplayName: "Other Org", OwnerUserID: "other-owner", OrganizationType: models.OrgTypeTeam, MaxGroups: 10, MaxMembers: 10, IsActive: true}
	other.ID = otherID
	require.NoError(t, db.Omit("Metadata", "OwnerIDs", "Members", "Groups").Create(other).Error)
	for userID, role := range map[string]models.OrganizationMemberRole{"other-owner": models.OrgRoleOwner, "teacher-1": models.OrgRoleMember, "other-learner": models.OrgRoleMember} {
		require.NoError(t, db.Omit("Metadata").Create(&models.OrganizationMember{OrganizationID: otherID, UserID: userID, Role: role, IsActive: true}).Error)
	}
	return db, orgID, otherID
}

// seedClass creates a class of orgID owned by owner, with members.
func seedClass(t *testing.T, db *gorm.DB, orgID uuid.UUID, name, owner string, members map[string]groupModels.GroupMemberRole) uuid.UUID {
	t.Helper()
	class := groupModels.ClassGroup{Name: name, DisplayName: name, OwnerUserID: owner, OrganizationID: &orgID, MaxMembers: 20}
	require.NoError(t, db.Omit("Metadata", "Members", "SubGroups", "ParentGroup").Create(&class).Error)
	for userID, role := range members {
		require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{GroupID: class.ID, UserID: userID, Role: role, IsActive: true}).Error)
	}
	return class.ID
}

// readMembersAs serves the real generic reads of the member rows for caller.
func readMembersAs(t *testing.T, db *gorm.DB, path, caller string, roles ...string) *httptest.ResponseRecorder {
	t.Helper()
	original := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = original })
	// The organization converter reads its features from the framework's database.
	previousDB := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = previousDB })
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

func TestOrganizationMemberList_Learner_ReadsOwnRowAndCurrentStaffOnly(t *testing.T) {
	db, orgID, _ := seedMemberReadOrg(t)

	listed := memberUserIDsOf(t, readMembersAs(t, db, "/api/v1/organization-members", "learner-1", "member"), orgID)

	assert.ElementsMatch(t, []string{"learner-1", "owner-1", "manager-1", "teacher-1", "comanager-1"}, listed)
}

func TestOrganizationMemberList_EachRole_ReadsTheRowsItNeeds(t *testing.T) {
	db, orgID, otherID := seedMemberReadOrg(t)
	current := []string{"owner-1", "manager-1", "teacher-1", "learner-1", "classmate-1", "comanager-1"}

	assert.ElementsMatch(t, current, memberUserIDsOf(t, readMembersAs(t, db, "/api/v1/organization-members", "teacher-1", "member"), orgID),
		"a trainer reads the current members, to name and enrol them, not the former ones")
	for _, manager := range []string{"manager-1", "owner-1"} {
		assert.ElementsMatch(t, append(current, "former-1", "exteacher-1"), memberUserIDsOf(t, readMembersAs(t, db, "/api/v1/organization-members", manager, "member"), orgID),
			"%s reads every row, former members included", manager)
	}
	assert.ElementsMatch(t, append(current, "former-1", "exteacher-1"), memberUserIDsOf(t, readMembersAs(t, db, "/api/v1/organization-members", "platform-admin", "administrator"), orgID))
	assert.ElementsMatch(t, []string{"teacher-1", "other-owner"}, memberUserIDsOf(t, readMembersAs(t, db, "/api/v1/organization-members", "teacher-1", "member"), otherID),
		"a trainer of one organization is a learner in another")
	assert.ElementsMatch(t, current, memberUserIDsOf(t, readMembersAs(t, db, "/api/v1/organization-members", "comanager-1", "member"), orgID),
		"a learner who co-manages a class teaches in the organization (CanTeachInOrg)")
	assert.Empty(t, memberUserIDsOf(t, readMembersAs(t, db, "/api/v1/organization-members", "former-1", "member"), orgID),
		"a former member reads no row")
}

func TestOrganizationMemberReadByID_Learner_FollowsTheListRule(t *testing.T) {
	db, orgID, _ := seedMemberReadOrg(t)
	rowOf := func(userID string) string {
		return "/api/v1/organization-members/" + loadMember(t, db, orgID, userID).ID.String()
	}

	for _, readable := range []string{"learner-1", "owner-1", "manager-1", "teacher-1", "comanager-1"} {
		assert.Equal(t, http.StatusOK, readMembersAs(t, db, rowOf(readable), "learner-1", "member").Code, readable)
	}
	for _, hidden := range []string{"classmate-1", "former-1", "exteacher-1"} {
		assert.Equal(t, http.StatusNotFound, readMembersAs(t, db, rowOf(hidden), "learner-1", "member").Code, hidden)
	}
	assert.Equal(t, http.StatusOK, readMembersAs(t, db, rowOf("former-1"), "manager-1", "member").Code)
	assert.Equal(t, http.StatusNotFound, readMembersAs(t, db, rowOf("exteacher-1"), "teacher-1", "member").Code)
}

func TestOrganizationMembersInclude_Learner_FollowsTheListRule(t *testing.T) {
	db, orgID, _ := seedMemberReadOrg(t)

	recorder := readMembersAs(t, db, "/api/v1/organizations/"+orgID.String()+"?include=Members", "learner-1", "member")

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var org struct {
		Members []struct {
			UserID string `json:"user_id"`
		} `json:"members"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &org))
	var included []string
	for _, member := range org.Members {
		included = append(included, member.UserID)
	}
	assert.ElementsMatch(t, []string{"learner-1", "owner-1", "manager-1", "teacher-1", "comanager-1"}, included)
}

// listOrganizationMembersAs serves GET /organizations/:id/members for caller.
func listOrganizationMembersAs(t *testing.T, db *gorm.DB, orgID uuid.UUID, caller string, roles ...string) []string {
	t.Helper()
	return listOrganizationMembersQueryAs(t, db, orgID, "", caller, roles...)
}

// listOrganizationMembersQueryAs is listOrganizationMembersAs with a query string.
func listOrganizationMembersQueryAs(t *testing.T, db *gorm.DB, orgID uuid.UUID, query, caller string, roles ...string) []string {
	t.Helper()
	installMockEnforcer(t)
	ctrl := orgController.NewOrganizationController(orgServices.NewOrganizationService(db), nil, nil, newDeletionService(db, nil), db)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", caller); c.Set("userRoles", roles) })
	router.GET("/api/v1/organizations/:id/members", ctrl.GetOrganizationMembers)
	recorder := httptest.NewRecorder()
	request, err := http.NewRequest(http.MethodGet, "/api/v1/organizations/"+orgID.String()+"/members?"+query, nil)
	require.NoError(t, err)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var rows []struct {
		UserID string `json:"user_id"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &rows))
	var userIDs []string
	for _, row := range rows {
		userIDs = append(userIDs, row.UserID)
	}
	return userIDs
}

func TestOrganizationMembersRoute_FollowsTheListRule(t *testing.T) {
	db, orgID, _ := seedMemberReadOrg(t)
	current := []string{"owner-1", "manager-1", "teacher-1", "learner-1", "classmate-1", "comanager-1"}

	assert.ElementsMatch(t, []string{"learner-1", "owner-1", "manager-1", "teacher-1", "comanager-1"}, listOrganizationMembersAs(t, db, orgID, "learner-1", "member"))
	assert.ElementsMatch(t, current, listOrganizationMembersAs(t, db, orgID, "teacher-1", "member"))
	assert.ElementsMatch(t, append(current, "former-1", "exteacher-1"), listOrganizationMembersAs(t, db, orgID, "manager-1", "member"))
	assert.ElementsMatch(t, append(current, "former-1", "exteacher-1"), listOrganizationMembersAs(t, db, orgID, "platform-admin", "administrator"))
}

// listOrganizationClassesAs serves GET /organizations/:id/groups?includes=Members
// for caller: each class's name and the user ids of its roster.
func listOrganizationClassesAs(t *testing.T, db *gorm.DB, orgID uuid.UUID, caller string, roles ...string) map[string][]string {
	t.Helper()
	original := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = original })
	// The classes' permissions ask their rules, which read the framework's database.
	previousDB := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = previousDB })
	groupRegistration.RegisterGroup(ems.GlobalEntityRegistrationService)
	groupRegistration.RegisterGroupMember(ems.GlobalEntityRegistrationService)

	ctrl := orgController.NewOrganizationController(orgServices.NewOrganizationService(db), nil, nil, newDeletionService(db, nil), db)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", caller); c.Set("userRoles", roles) })
	router.GET("/api/v1/organizations/:id/groups", ctrl.GetOrganizationGroups)
	recorder := httptest.NewRecorder()
	request, err := http.NewRequest(http.MethodGet, "/api/v1/organizations/"+orgID.String()+"/groups?includes=Members", nil)
	require.NoError(t, err)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var classes []struct {
		Name    string `json:"name"`
		Members []struct {
			UserID string `json:"user_id"`
		} `json:"members"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &classes))
	rosters := map[string][]string{}
	for _, class := range classes {
		rosters[class.Name] = []string{}
		for _, member := range class.Members {
			rosters[class.Name] = append(rosters[class.Name], member.UserID)
		}
	}
	return rosters
}

func TestOrganizationClassesRoute_Learner_GetsOnlyTheirClasses(t *testing.T) {
	db, orgID, _ := seedMemberReadOrg(t)

	rosters := listOrganizationClassesAs(t, db, orgID, "learner-1", "member")

	assert.ElementsMatch(t, []string{"class-a"}, slices.Collect(maps.Keys(rosters)), "a learner gets no class they are not in")
	assert.ElementsMatch(t, []string{"comanager-1", "learner-1"}, rosters["class-a"])
	assert.NotContains(t, rosters["class-a"], "former-1")
	assert.Len(t, listOrganizationClassesAs(t, db, orgID, "manager-1", "member"), 2, "a manager gets every class")
}
