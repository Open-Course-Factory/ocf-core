package organizations_tests

import (
	"errors"
	"net/url"
	"testing"

	"soli/formations/src/entityManagement/hooks"
	orgHooks "soli/formations/src/organizations/hooks"
	"soli/formations/src/organizations/models"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The roster shows who added a member: the caller, never a name the request
// body made up (#722).
func TestOrgMemberValidation_InvitedBy_IsTheCallerWhateverTheBodySays(t *testing.T) {
	installMockEnforcer(t)
	db := newOrgRoleCapDB(t)
	orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{"owner-1": models.OrgRoleOwner})
	member := &models.OrganizationMember{OrganizationID: orgID, UserEmail: "learner@example.com", Role: models.OrgRoleMember, InvitedBy: "someone-else"}

	err := orgHooks.NewOrganizationMemberValidationHook(db, newFakeIdentity("learner")).Execute(&hooks.HookContext{
		NewEntity: member, HookType: hooks.BeforeCreate, UserID: "owner-1", UserRoles: platformMember,
	})

	require.NoError(t, err)
	assert.Equal(t, "owner-1", member.InvitedBy)
}

// unreachableAccounts fails the lookup the way the Casdoor SDK does: its error
// quotes the get-user URL, email included.
type unreachableAccounts struct{}

func (unreachableAccounts) GetUserByEmail(email string) (*casdoorsdk.User, error) {
	return nil, &url.Error{Op: "Get", URL: "https://idp.test/api/get-user?email=" + email, Err: errors.New("connection refused")}
}

// A failed lookup never answers with the email it looked up (RGPD).
func TestOrgMemberValidation_LookupFails_AnswerHoldsNoEmail(t *testing.T) {
	installMockEnforcer(t)
	db := newOrgRoleCapDB(t)
	orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{"owner-1": models.OrgRoleOwner})
	member := &models.OrganizationMember{OrganizationID: orgID, UserEmail: "learner@example.com", Role: models.OrgRoleMember}

	err := orgHooks.NewOrganizationMemberValidationHook(db, unreachableAccounts{}).Execute(&hooks.HookContext{
		NewEntity: member, HookType: hooks.BeforeCreate, UserID: "owner-1", UserRoles: platformMember,
	})

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "learner@example.com")
	assert.Empty(t, member.UserID)
}
