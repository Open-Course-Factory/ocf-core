package groups_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
)

const (
	student1Email = "student1@example.test"
	student2Email = "student2@example.test"
)

// serveRosterUsers points the Casdoor client at a fake directory holding the
// fixture's students, so the roster rows carry real user details.
func serveRosterUsers(t *testing.T) {
	t.Helper()
	users := []casdoorsdk.User{
		{Id: "userStudent1", Name: "student1", Email: student1Email},
		{Id: "userStudent2", Name: "student2", Email: student2Email},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "data": users})
	}))
	t.Cleanup(server.Close)
	casdoorsdk.InitConfig(server.URL, "dummy", "dummy", "dummy", "dummy", "dummy")
	// Back to registerClassEntities' unreachable directory. The package's
	// user cache keeps these users for its 30s TTL: it has no reset.
	t.Cleanup(func() { casdoorsdk.InitConfig("http://localhost:0", "dummy", "dummy", "dummy", "dummy", "dummy") })
}

func TestRosterEmail_ShownOnlyToTheUserAndTheClassManagers(t *testing.T) {
	registerClassEntities(t)
	serveRosterUsers(t)
	db := setupGroupMemberVisibilityDB(t)
	orgOne, _, groupID := seedFixture(t, db)
	addOrgMember(t, db, orgOne, "orgManager", orgModels.OrgRoleManager)
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
		GroupID: groupID, UserID: "classManager", Role: groupModels.GroupMemberRoleManager, JoinedAt: time.Now(), IsActive: true,
	}).Error)

	var student2 groupModels.GroupMember
	require.NoError(t, db.First(&student2, "user_id = ?", "userStudent2").Error)
	list := "/api/v1/group-members?group_id=" + groupID.String()
	byID := "/api/v1/group-members/" + student2.ID.String()

	for _, path := range []string{list, list + "&cursor="} {
		learnerList := readByIDAs(t, db, path, "userStudent1", "member")
		require.Equal(t, http.StatusOK, learnerList.Code, path)
		assert.Contains(t, learnerList.Body.String(), "student2", "a learner still sees a classmate's name: %s", path)
		assert.NotContains(t, learnerList.Body.String(), student2Email, "a learner must not see a classmate's email: %s", path)
		assert.Contains(t, learnerList.Body.String(), student1Email, "a learner sees their own email: %s", path)
	}

	learnerByID := readByIDAs(t, db, byID, "userStudent1", "member")
	require.Equal(t, http.StatusOK, learnerByID.Code)
	assert.NotContains(t, learnerByID.Body.String(), student2Email)

	// A class's nested roster carries no user details at all today.
	learnerInclude := readByIDAs(t, db, "/api/v1/class-groups/"+groupID.String()+"?include=Members", "userStudent1", "member")
	require.Equal(t, http.StatusOK, learnerInclude.Code)
	assert.Contains(t, learnerInclude.Body.String(), "userStudent2")
	assert.NotContains(t, learnerInclude.Body.String(), student2Email)

	for _, caller := range [][]string{{"classManager", "member"}, {"orgManager", "member"}, {"platform-admin", "administrator"}} {
		for _, path := range []string{list, list + "&cursor=", byID} {
			response := readByIDAs(t, db, path, caller[0], caller[1])
			require.Equal(t, http.StatusOK, response.Code, "%s reading %s", caller[0], path)
			assert.Contains(t, response.Body.String(), student2Email, "%s reading %s", caller[0], path)
		}
	}
}

// A caller who learns in one class and manages another sees a shared
// classmate's email on the managed class's row only, even when one request
// returns both rows.
func TestRosterEmail_LearnerInOneClassManagerOfAnother_EmailOnTheManagedRowOnly(t *testing.T) {
	registerClassEntities(t)
	serveRosterUsers(t)
	db := setupGroupMemberVisibilityDB(t)
	orgOne, _, learnedClass := seedFixture(t, db)

	managedClass := &groupModels.ClassGroup{Name: "GroupH", DisplayName: "Group H", OwnerUserID: "userTeacher", OrganizationID: &orgOne, MaxMembers: 50}
	managedClass.ID = uuid.New()
	require.NoError(t, db.Omit("Metadata", "Members", "SubGroups", "ParentGroup").Create(managedClass).Error)
	for userID, role := range map[string]groupModels.GroupMemberRole{"userStudent1": groupModels.GroupMemberRoleManager, "userStudent2": groupModels.GroupMemberRoleMember} {
		require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
			GroupID: managedClass.ID, UserID: userID, Role: role, JoinedAt: time.Now(), IsActive: true,
		}).Error)
	}

	for _, path := range []string{"/api/v1/group-members", "/api/v1/group-members?cursor="} {
		response := readByIDAs(t, db, path, "userStudent1", "member")
		require.Equal(t, http.StatusOK, response.Code, path)
		require.Contains(t, response.Body.String(), managedClass.ID.String(), path)
		assert.Equal(t, 1, strings.Count(response.Body.String(), student2Email), "only the managed class's row carries it: %s", path)
	}

	for class, wantEmail := range map[uuid.UUID]bool{learnedClass: false, managedClass.ID: true} {
		var row groupModels.GroupMember
		require.NoError(t, db.First(&row, "group_id = ? AND user_id = ?", class, "userStudent2").Error)
		body := readByIDAs(t, db, "/api/v1/group-members/"+row.ID.String(), "userStudent1", "member").Body.String()
		assert.Equal(t, wantEmail, strings.Contains(body, student2Email), "class %s", class)
	}
}
