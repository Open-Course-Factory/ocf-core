package organizations_tests

// Only the owner, an active manager or a platform administrator edits an
// organization through PATCH /organizations/:id (#716). Casbin is no guard
// here: the CSV import used to grant the member PATCH on the organization, and
// offboarding revoked nothing. The positive cases (owner, manager, platform
// administrator, the settings pages' payloads) live in
// organizationAdminOnlyFields_test.go.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/organizations/models"
)

func TestOrganizationPatch_ImportedMember_Refused(t *testing.T) {
	db := newOffboardingDB(t)
	installMockEnforcer(t)
	identity := newFakeIdentity("student-a")
	orgID := seedTeamOrg(t, db, "owner-1", nil)
	require.NoError(t, newOffboardingService(db, identity).Enrol(orgID, "student-a", true))
	registerOrgHooks(t, db, nil)
	before := loadOrganization(t, db, orgID)

	rec := patchOrganization(t, db, orgID, "student-a", platformMember, `{"display_name":"Hijacked"}`)

	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, before.DisplayName, loadOrganization(t, db, orgID).DisplayName)
}

func TestOrganizationPatch_OffboardedManager_Refused(t *testing.T) {
	db := newOffboardingDB(t)
	installMockEnforcer(t)
	identity := newFakeIdentity("manager-a")
	orgID := seedTeamOrg(t, db, "owner-1", nil)
	seedMember(t, db, orgID, "manager-a", models.OrgRoleManager)
	require.NoError(t, newOffboardingService(db, identity).Offboard(orgID, []string{"manager-a"}, "owner-1"))
	registerOrgHooks(t, db, nil)
	before := loadOrganization(t, db, orgID)

	rec := patchOrganization(t, db, orgID, "manager-a", platformMember, `{"display_name":"Hijacked"}`)

	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, before.DisplayName, loadOrganization(t, db, orgID).DisplayName)
}

// The body OrganizationIdentitySettings.vue (ocf-front) sends for a manager.
func TestOrganizationPatch_Manager_IdentitySettingsPayloadApplied(t *testing.T) {
	db, orgID := seedGenericWritesOrg(t)

	rec := patchOrganization(t, db, orgID, "manager-1", platformMember,
		`{"display_name":"Renamed","description":"Our school","siret":"","training_declaration_number":""}`)

	require.Less(t, rec.Code, 300, rec.Body.String())
	after := loadOrganization(t, db, orgID)
	assert.Equal(t, "Renamed", after.DisplayName)
	assert.Equal(t, "Our school", after.Description)
}

func TestCsvImportEnrol_GrantsWhatAnOrdinaryMemberGets(t *testing.T) {
	db := newOffboardingDB(t)
	enforcer := installMockEnforcer(t)
	orgID := seedTeamOrg(t, db, "owner-1", nil)

	require.NoError(t, newOffboardingService(db, newFakeIdentity("student-a")).Enrol(orgID, "student-a", true))

	assert.True(t, hasGroupingCall(enforcer.AddGroupingPolicyCalls, "student-a", orgGrouping(orgID)),
		"an imported member joins the organization's member role, like any member")
	for _, call := range enforcer.AddPolicyCalls {
		assert.NotEqual(t, "student-a", call[0], "no policy is granted to the member directly: %v", call)
	}
}

func TestOffboard_RevokesTheMembersOrganizationGrants(t *testing.T) {
	db := newOffboardingDB(t)
	enforcer := installMockEnforcer(t)
	orgID := seedTeamOrg(t, db, "owner-1", nil)
	seedMember(t, db, orgID, "manager-a", models.OrgRoleManager)

	require.NoError(t, newOffboardingService(db, newFakeIdentity("manager-a")).Offboard(orgID, []string{"manager-a"}, "owner-1"))

	assert.True(t, hasGroupingCall(enforcer.RemoveGroupingPolicyCalls, "manager-a", orgGrouping(orgID)))
	assert.True(t, hasGroupingCall(enforcer.RemoveGroupingPolicyCalls, "manager-a", orgManagerGrouping(orgID)))
}

func TestReinstate_GivesBackTheMembersOrganizationGrants(t *testing.T) {
	db := newOffboardingDB(t)
	enforcer := installMockEnforcer(t)
	orgID := seedTeamOrg(t, db, "owner-1", nil)
	seedMember(t, db, orgID, "manager-a", models.OrgRoleManager)
	svc := newOffboardingService(db, newFakeIdentity("manager-a"))
	require.NoError(t, svc.Offboard(orgID, []string{"manager-a"}, "owner-1"))
	enforcer.Reset()

	require.NoError(t, svc.Reinstate(orgID, "manager-a", "owner-1"))

	assert.True(t, hasGroupingCall(enforcer.AddGroupingPolicyCalls, "manager-a", orgGrouping(orgID)))
	assert.True(t, hasGroupingCall(enforcer.AddGroupingPolicyCalls, "manager-a", orgManagerGrouping(orgID)))
}

func TestReinstate_FailedUnblock_GivesBackNoGrant(t *testing.T) {
	db := newOffboardingDB(t)
	enforcer := installMockEnforcer(t)
	identity := newFakeIdentity("manager-a")
	orgID := seedTeamOrg(t, db, "owner-1", nil)
	seedMember(t, db, orgID, "manager-a", models.OrgRoleManager)
	markCreatedByOrganization(t, db, orgID, "manager-a")
	svc := newOffboardingService(db, identity)
	require.NoError(t, svc.Offboard(orgID, []string{"manager-a"}, "owner-1"))
	require.True(t, identity.forbidden["manager-a"])
	enforcer.Reset()
	identity.affected = false

	require.Error(t, svc.Reinstate(orgID, "manager-a", "owner-1"))

	assert.False(t, loadMember(t, db, orgID, "manager-a").IsActive, "the reinstatement rolled back")
	assert.Empty(t, enforcer.AddGroupingPolicyCalls, "a rolled-back reinstatement gives back no Casbin role")
}
