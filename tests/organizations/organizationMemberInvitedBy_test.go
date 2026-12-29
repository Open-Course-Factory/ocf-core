package organizations_tests

import (
	"testing"

	"soli/formations/src/entityManagement/hooks"
	orgHooks "soli/formations/src/organizations/hooks"
	"soli/formations/src/organizations/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The roster shows who added a member: the caller, never a name the request
// body made up (#722).
func TestOrgMemberValidation_InvitedBy_IsTheCallerWhateverTheBodySays(t *testing.T) {
	installMockEnforcer(t)
	db := newOrgRoleCapDB(t)
	orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{"owner-1": models.OrgRoleOwner})
	member := &models.OrganizationMember{OrganizationID: orgID, UserID: "learner", Role: models.OrgRoleMember, InvitedBy: "someone-else"}

	err := orgHooks.NewOrganizationMemberValidationHook(db).Execute(&hooks.HookContext{
		NewEntity: member, HookType: hooks.BeforeCreate, UserID: "owner-1", UserRoles: platformMember,
	})

	require.NoError(t, err)
	assert.Equal(t, "owner-1", member.InvitedBy)
}
