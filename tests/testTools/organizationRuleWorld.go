package test_tools

import (
	"testing"

	access "soli/formations/src/auth/access"
	orgModels "soli/formations/src/organizations/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// OrganizationRuleWorld is what the organization rules are judged on, on
// SQLite and on PostgreSQL alike: Live, with its staff and a deactivated
// manager; Rowless, whose owner has no membership row; Gone, deleted, where
// its owner and manager keep their rows.
type OrganizationRuleWorld struct {
	Live, Rowless, Gone uuid.UUID
	suffix              string
}

// OrganizationRuleUsers are the callers judged: the empty caller, Live's
// owner, manager, teacher, learner and deactivated manager, Rowless's owner and
// an outsider.
var OrganizationRuleUsers = []string{"", "owner", "manager", "teacher", "learner", "offboarded", "rowless-owner", "outsider"}

// SeedOrganizationRuleWorld seeds the world in db. suffix keeps its names and
// users apart from other rows of a shared database ("" for a fresh one).
func SeedOrganizationRuleWorld(t *testing.T, db *gorm.DB, suffix string) OrganizationRuleWorld {
	t.Helper()
	w := OrganizationRuleWorld{suffix: suffix}
	newOrg := func(name, owner string) uuid.UUID {
		org := orgModels.Organization{Name: name + suffix, DisplayName: name, OwnerUserID: w.User(owner), OrganizationType: orgModels.OrgTypeTeam, MaxMembers: 10, IsActive: true}
		require.NoError(t, db.Omit("Metadata", "Members", "Groups").Create(&org).Error)
		return org.ID
	}
	enrol := func(org uuid.UUID, user string, role orgModels.OrganizationMemberRole, active bool) {
		member := orgModels.OrganizationMember{OrganizationID: org, UserID: w.User(user), Role: role, IsActive: true}
		require.NoError(t, db.Omit("Metadata").Create(&member).Error)
		require.NoError(t, db.Model(&member).Update("is_active", active).Error)
	}
	w.Live, w.Rowless, w.Gone = newOrg("live", "owner"), newOrg("rowless", "rowless-owner"), newOrg("gone", "owner")
	enrol(w.Live, "owner", orgModels.OrgRoleOwner, true)
	enrol(w.Live, "manager", orgModels.OrgRoleManager, true)
	enrol(w.Live, "teacher", orgModels.OrganizationMemberRole(access.RoleTeacher), true)
	enrol(w.Live, "learner", orgModels.OrgRoleMember, true)
	enrol(w.Live, "offboarded", orgModels.OrgRoleManager, false)
	enrol(w.Gone, "owner", orgModels.OrgRoleOwner, true)
	enrol(w.Gone, "manager", orgModels.OrgRoleManager, true)
	require.NoError(t, db.Delete(&orgModels.Organization{}, "id = ?", w.Gone).Error)
	return w
}

// User is the stored id of one of OrganizationRuleUsers.
func (w OrganizationRuleWorld) User(name string) string {
	if name == "" {
		return ""
	}
	return name + w.suffix
}

// Callers are OrganizationRuleUsers as platform members.
func (w OrganizationRuleWorld) Callers() []access.Caller {
	callers := make([]access.Caller, 0, len(OrganizationRuleUsers))
	for _, user := range OrganizationRuleUsers {
		callers = append(callers, access.Caller{UserID: w.User(user), Roles: []string{access.RoleMember}})
	}
	return callers
}

// Label names one of the world's organizations.
func (w OrganizationRuleWorld) Label(id uuid.UUID) string {
	return map[uuid.UUID]string{w.Live: "live", w.Rowless: "rowless", w.Gone: "gone"}[id]
}

// AssertOrganizationRulesAgree checks, on db, that each organization rule's
// read scope agrees with its answer on the loaded rows of the world, the
// deleted one included, and pins what each caller reads, manages and owns.
func AssertOrganizationRulesAgree(t *testing.T, db *gorm.DB, w OrganizationRuleWorld) {
	t.Helper()
	ids := []uuid.UUID{w.Live, w.Rowless, w.Gone}
	var organizations []orgModels.Organization
	require.NoError(t, db.Unscoped().Where("id IN ?", ids).Find(&organizations).Error)
	loaded := make([]any, len(organizations))
	for i := range organizations {
		loaded[i] = &organizations[i]
	}
	agreement := RuleAgreement{
		DB: db, Query: func() *gorm.DB { return db.Model(&orgModels.Organization{}).Where("organizations.id IN ?", ids) }, IDColumn: "organizations.id",
		Rows: loaded, IDOf: func(row any) uuid.UUID { return row.(*orgModels.Organization).ID },
	}
	got := map[string]map[string][]string{}
	for _, user := range OrganizationRuleUsers {
		got[user] = map[string][]string{}
	}
	for _, judged := range []struct {
		name string
		rule access.Rule
	}{{"reads", orgModels.OrganizationReaders}, {"manages", orgModels.OrganizationManagers}, {"owns", orgModels.OrganizationOwners}} {
		scoped := agreement.AssertScopeAgreesWithAllows(t, judged.name, judged.rule, w.Callers())
		for _, user := range OrganizationRuleUsers {
			labels := []string{}
			for _, id := range scoped[w.User(user)] {
				labels = append(labels, w.Label(id))
			}
			got[user][judged.name] = labels
		}
	}
	live := []string{"live"}
	require.Equal(t, map[string]map[string][]string{
		"":              {"reads": {}, "manages": {}, "owns": {}},
		"owner":         {"reads": live, "manages": live, "owns": live},
		"manager":       {"reads": live, "manages": live, "owns": {}},
		"teacher":       {"reads": live, "manages": {}, "owns": {}},
		"learner":       {"reads": live, "manages": {}, "owns": {}},
		"offboarded":    {"reads": {}, "manages": {}, "owns": {}},
		"rowless-owner": {"reads": {}, "manages": {}, "owns": {}}, // owner_user_id alone grants nothing: the membership row is the one truth
		"outsider":      {"reads": {}, "manages": {}, "owns": {}},
	}, got)
}
