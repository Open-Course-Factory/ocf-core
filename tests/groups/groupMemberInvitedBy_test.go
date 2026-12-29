package groups_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/entityManagement/hooks"
	groupHooks "soli/formations/src/groups/hooks"
	groupModels "soli/formations/src/groups/models"
)

// The roster shows who added a member: the caller, never a name the request
// body made up (#722).
func TestGroupMemberValidation_InvitedBy_IsTheCallerWhateverTheBodySays(t *testing.T) {
	db := freshTestDB(t)
	class := seedGroup(t, db, "teacher")
	seedMembership(t, db, class.ID, "teacher", groupModels.GroupMemberRoleOwner)
	member := &groupModels.GroupMember{GroupID: class.ID, UserID: "learner", Role: groupModels.GroupMemberRoleMember, InvitedBy: "someone-else"}

	err := groupHooks.NewGroupMemberValidationHook(db).Execute(&hooks.HookContext{
		NewEntity: member, HookType: hooks.BeforeCreate, UserID: "teacher", UserRoles: []string{"member"},
	})

	require.NoError(t, err)
	assert.Equal(t, "teacher", member.InvitedBy)
}
