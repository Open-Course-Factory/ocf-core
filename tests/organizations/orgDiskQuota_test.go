package organizations_tests

// An organization's extra-disk quota is a platform decision: only a platform
// administrator sets it, as an organization's plan.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/organizations/models"
)

func TestExtraDiskQuota_OnlyAPlatformAdministratorMayChangeIt(t *testing.T) {
	installMockEnforcer(t)
	db := newOrgRoleCapDB(t)
	orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{"owner-1": models.OrgRoleOwner})
	registerOrgHooks(t, db, nil)
	var org models.Organization
	require.NoError(t, db.First(&org, "id = ?", orgID).Error)

	patch := func(actor string, roles []string, quotaGB int) (map[string]any, error) {
		updates := map[string]any{"extra_disk_quota_gb": quotaGB}
		return updates, hooks.GlobalHookRegistry.ExecuteHooks(&hooks.HookContext{
			EntityName: "Organization", HookType: hooks.BeforeUpdate, EntityID: orgID, OldEntity: &org,
			NewEntity: updates, UserID: actor, UserRoles: roles,
		})
	}

	updates, err := patch("owner-1", platformMember, 500)
	require.NoError(t, err)
	assert.NotContains(t, updates, "extra_disk_quota_gb", "the owner's own quota is dropped from their patch, as a plan is")
	updates, err = patch("platform-admin", []string{"administrator"}, 500)
	require.NoError(t, err)
	assert.Equal(t, 500, updates["extra_disk_quota_gb"])
	_, err = patch("platform-admin", []string{"administrator"}, -1)
	assert.Error(t, err, "a quota is never negative")
}
