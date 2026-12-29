package groups_tests

// #722: someone with no hold on a class must not learn who is on its roster
// by trying to add people to it. The refusal they get is the same whether
// the person is already in the class or not, and whether the class exists.

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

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
	env.as("outsider")

	for name, groupID := range map[string]uuid.UUID{
		"class": class.ID, "group of the class": group.ID, "class that does not exist": uuid.New(),
	} {
		t.Run(name, func(t *testing.T) {
			post := func(userID string) (int, string) {
				rec := env.do(http.MethodPost, "/api/v1/group-members", dto.CreateGroupMemberInput{
					GroupID: groupID, UserID: userID, Role: groupModels.GroupMemberRoleMember,
				})
				return rec.Code, rec.Body.String()
			}

			memberCode, memberBody := post("enrolled-learner")
			strangerCode, strangerBody := post("stranger")

			assert.Equal(t, http.StatusForbidden, memberCode, memberBody)
			assert.Equal(t, memberCode, strangerCode)
			assert.Equal(t, memberBody, strangerBody, "the refusal must not tell who is on the roster")
			assert.Zero(t, countGroupMembersWithUserID(env, groupID, "stranger"), "no membership row may be written")
		})
	}
}
