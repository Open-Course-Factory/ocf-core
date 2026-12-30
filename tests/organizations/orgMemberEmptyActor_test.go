package organizations_tests

// Tests for M5 (deny-when-actor-unknown), organization-member writes.
//
// An unknown actor (ctx.UserID == "") reaching a member add or removal is
// refused by the member rows' rule hook (OrganizationMemberWriters), which
// refuses an empty caller unless the write runs as the system caller. Not
// reachable over HTTP (every generic write needs a login), so not in the
// groups_orgs_rights matrix.
//
// Helpers newOrgRoleCapDB and seedOrgWithMembers are shared with
// organizationMemberRoleCap_test.go (same package) and are reused, not redefined.

import (
	"testing"

	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/organizations/models"

	"github.com/stretchr/testify/require"
)

// TestOrgMemberAddHook_EmptyActor_Denied — adding a member with an unknown actor
// is denied by the rule hook, before the member hooks run.
func TestOrgMemberAddHook_EmptyActor_Denied(t *testing.T) {
	const ownerID = "org-owner-account"

	db := newOrgRoleCapDB(t)
	orgID := seedOrgWithMembers(t, db, ownerID, map[string]models.OrganizationMemberRole{
		ownerID: models.OrgRoleOwner,
	})

	registerOrgHooks(t, db, nil)

	ctx := &hooks.HookContext{
		EntityName: "OrganizationMember",
		HookType:   hooks.BeforeCreate,
		NewEntity: &models.OrganizationMember{
			OrganizationID: orgID,
			UserID:         "brand-new-target",
			Role:           models.OrgRoleMember,
		},
		UserID:    "", // unknown actor
		UserRoles: nil,
	}

	err := hooks.GlobalHookRegistry.ExecuteHooks(ctx)
	require.ErrorContains(t, err, "permission denied on this OrganizationMember",
		"adding an organization member with an unknown actor (empty UserID) must be denied; "+
			"the manage-permission check must not be skipped for an empty actor")
}

// TestOrgMemberDeleteHook_EmptyActor_Denied — removing a (non-owner) member with an
// unknown actor is denied by the rule hook, before the member hooks revoke anything.
func TestOrgMemberDeleteHook_EmptyActor_Denied(t *testing.T) {
	const (
		ownerID  = "org-owner-account"
		targetID = "member-to-remove"
	)

	installMockEnforcer(t)
	db := newOrgRoleCapDB(t)
	orgID := seedOrgWithMembers(t, db, ownerID, map[string]models.OrganizationMemberRole{
		ownerID:  models.OrgRoleOwner,
		targetID: models.OrgRoleMember,
	})

	registerOrgHooks(t, db, nil)

	ctx := &hooks.HookContext{
		EntityName: "OrganizationMember",
		HookType:   hooks.BeforeDelete,
		NewEntity: &models.OrganizationMember{
			OrganizationID: orgID,
			UserID:         targetID,
			Role:           models.OrgRoleMember, // non-owner: step-1 owner guard does not short-circuit
		},
		UserID:    "", // unknown actor
		UserRoles: nil,
	}

	err := hooks.GlobalHookRegistry.ExecuteHooks(ctx)
	// Refused as a missing row: an unknown actor reads no member row.
	require.ErrorContains(t, err, entityErrors.ErrEntityNotFound.Error(),
		"removing an organization member with an unknown actor (empty UserID) must be denied; "+
			"the manage-permission check must not be skipped for an empty actor")
}
