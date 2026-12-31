package groups_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/entityManagement/hooks"
	groupHooks "soli/formations/src/groups/hooks"
	groupModels "soli/formations/src/groups/models"
	testTools "soli/formations/tests/testTools"
)

// The roster shows who added a member: the caller, never a name the request
// body made up (#722).
func TestGroupMemberValidation_InvitedBy_IsTheCallerWhateverTheBodySays(t *testing.T) {
	db := freshTestDB(t)
	class := seedGroup(t, db, "teacher")
	seedMembership(t, db, class.ID, "teacher", groupModels.GroupMemberRoleOwner)
	member := &groupModels.GroupMember{GroupID: class.ID, UserEmail: testTools.AccountEmail("learner"), Role: groupModels.GroupMemberRoleMember, InvitedBy: "someone-else"}

	err := groupHooks.NewGroupMemberValidationHook(db, testTools.EmailAccounts{}).Execute(&hooks.HookContext{
		NewEntity: member, HookType: hooks.BeforeCreate, UserID: "teacher", UserRoles: []string{"member"},
	})

	require.NoError(t, err)
	assert.Equal(t, "teacher", member.InvitedBy)
}

// An email and an id in one body: the email decides, so an id read off another
// roster never rides along with an email the caller knows (#722).
func TestGroupMemberValidation_EmailAndID_TheEmailDecides(t *testing.T) {
	db := freshTestDB(t)
	class := seedGroup(t, db, "teacher")
	seedMembership(t, db, class.ID, "teacher", groupModels.GroupMemberRoleOwner)
	member := &groupModels.GroupMember{GroupID: class.ID, UserID: "stranger", UserEmail: testTools.AccountEmail("learner"), Role: groupModels.GroupMemberRoleMember}

	err := groupHooks.NewGroupMemberValidationHook(db, testTools.EmailAccounts{}).Execute(&hooks.HookContext{
		NewEntity: member, HookType: hooks.BeforeCreate, UserID: "teacher", UserRoles: []string{"member"},
	})

	require.NoError(t, err)
	assert.Equal(t, "learner", member.UserID)
}

// Spaces around a pasted email are not part of it.
func TestGroupMemberValidation_EmailWithSpaces_FindsTheAccount(t *testing.T) {
	db := freshTestDB(t)
	class := seedGroup(t, db, "teacher")
	seedMembership(t, db, class.ID, "teacher", groupModels.GroupMemberRoleOwner)
	member := &groupModels.GroupMember{GroupID: class.ID, UserEmail: "  " + testTools.AccountEmail("learner") + " ", Role: groupModels.GroupMemberRoleMember}

	err := groupHooks.NewGroupMemberValidationHook(db, testTools.EmailAccounts{}).Execute(&hooks.HookContext{
		NewEntity: member, HookType: hooks.BeforeCreate, UserID: "teacher", UserRoles: []string{"member"},
	})

	require.NoError(t, err)
	assert.Equal(t, "learner", member.UserID)
}
