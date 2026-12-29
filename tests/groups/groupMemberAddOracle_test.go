package groups_tests

// #722: someone with no hold on a class must not learn who is on its roster
// by trying to add people to it. The refusal they get is the same whether
// the person is already in the class or not, and whether the class exists
// or is archived.

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/groups/dto"
	groupModels "soli/formations/src/groups/models"
)

func TestGroupMemberCreate_Outsider_GetsTheSameRefusalForARosterMemberAndAStranger(t *testing.T) {
	env := setupClassArchiveEnv(t)
	class := seedClass(t, env.db, "promo", "teacher", nil)
	seedClassMember(t, env.db, class.ID, "teacher", groupModels.GroupMemberRoleOwner)
	seedClassMember(t, env.db, class.ID, "enrolled-learner", groupModels.GroupMemberRoleMember)
	group := seedChildGroup(t, env.db, "teacher", class.ID)
	seedMembership(t, env.db, group.ID, "enrolled-learner", groupModels.GroupMemberRoleMember)
	archived := seedClass(t, env.db, "old-promo", "teacher", nil)
	seedClassMember(t, env.db, archived.ID, "teacher", groupModels.GroupMemberRoleOwner)
	seedClassMember(t, env.db, archived.ID, "enrolled-learner", groupModels.GroupMemberRoleMember)
	env.as("teacher")
	env.archive(t, archived.ID)
	env.as("outsider")

	post := func(groupID uuid.UUID, userID string) (int, string) {
		rec := env.do(http.MethodPost, "/api/v1/group-members", dto.CreateGroupMemberInput{
			GroupID: groupID, UserID: userID, Role: groupModels.GroupMemberRoleMember,
		})
		return rec.Code, rec.Body.String()
	}
	code, refusal := post(class.ID, "stranger")
	require.Equal(t, http.StatusForbidden, code, refusal)

	targets := []struct {
		name    string
		groupID uuid.UUID
	}{
		{"class", class.ID},
		{"group of the class", group.ID},
		{"archived class", archived.ID},
		{"class that does not exist", uuid.New()},
	}
	for _, target := range targets {
		t.Run(target.name, func(t *testing.T) {
			for _, userID := range []string{"enrolled-learner", "stranger"} {
				code, body := post(target.groupID, userID)
				assert.Equal(t, http.StatusForbidden, code, userID)
				assert.Equal(t, refusal, body, "%s: the refusal must not tell who is on the roster or what the class is", userID)
			}
			assert.Zero(t, countGroupMembersWithUserID(env, target.groupID, "stranger"), "no membership row may be written")
		})
	}
}
