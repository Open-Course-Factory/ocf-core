package test_tools

import (
	"slices"
	"testing"

	access "soli/formations/src/auth/access"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// OrganizationMemberRuleUsers are the callers the member row rules are judged
// for: OrganizationRuleUsers, a second learner of Live, a learner of Live who
// co-manages one of its classes, and a learner of Rowless.
var OrganizationMemberRuleUsers = append(slices.Clone(OrganizationRuleUsers), "classmate", "comanager", "rowless-learner")

// SeedOrganizationMemberRuleWorld is OrganizationRuleWorld with the rows the
// member rules tell apart: classmate and comanager in Live, comanager managing
// a class of Live taught by teacher, and rowless-learner in Rowless. db needs
// the class tables.
func SeedOrganizationMemberRuleWorld(t *testing.T, db *gorm.DB, suffix string) OrganizationRuleWorld {
	t.Helper()
	w := SeedOrganizationRuleWorld(t, db, suffix)
	for org, users := range map[uuid.UUID][]string{w.Live: {"classmate", "comanager"}, w.Rowless: {"rowless-learner"}} {
		for _, user := range users {
			require.NoError(t, db.Omit("Metadata").Create(&orgModels.OrganizationMember{OrganizationID: org, UserID: w.User(user), Role: orgModels.OrgRoleMember, IsActive: true}).Error)
		}
	}
	class := groupModels.ClassGroup{Name: "class" + suffix, DisplayName: "class", OwnerUserID: w.User("teacher"), OrganizationID: &w.Live, MaxMembers: 10}
	require.NoError(t, db.Omit("Metadata", "Members", "SubGroups", "ParentGroup").Create(&class).Error)
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{GroupID: class.ID, UserID: w.User("comanager"), Role: groupModels.GroupMemberRoleManager, IsActive: true}).Error)
	return w
}

// AssertOrganizationMemberRulesAgree checks, on db, that the member row rules'
// read scope agrees with their answer on every loaded member row of the world,
// the deleted organization's included, and pins the rows each caller reads and
// writes, as "organization/user".
func AssertOrganizationMemberRulesAgree(t *testing.T, db *gorm.DB, w OrganizationRuleWorld) {
	t.Helper()
	orgs := []uuid.UUID{w.Live, w.Rowless, w.Gone}
	var members []orgModels.OrganizationMember
	require.NoError(t, db.Where("organization_id IN ?", orgs).Find(&members).Error)
	loaded := make([]any, len(members))
	labels := map[uuid.UUID]string{}
	for i := range members {
		loaded[i] = &members[i]
		labels[members[i].ID] = w.Label(members[i].OrganizationID) + "/" + members[i].UserID[:len(members[i].UserID)-len(w.suffix)]
	}
	agreement := RuleAgreement{
		DB: db, Query: func() *gorm.DB {
			return db.Model(&orgModels.OrganizationMember{}).Where("organization_members.organization_id IN ?", orgs)
		}, IDColumn: "organization_members.id",
		Rows: loaded, IDOf: func(row any) uuid.UUID { return row.(*orgModels.OrganizationMember).ID },
	}
	callers := make([]access.Caller, 0, len(OrganizationMemberRuleUsers))
	for _, user := range OrganizationMemberRuleUsers {
		callers = append(callers, access.Caller{UserID: w.User(user), Roles: []string{access.RoleMember}})
	}
	got := map[string]map[string][]string{}
	for _, user := range OrganizationMemberRuleUsers {
		got[user] = map[string][]string{}
	}
	for _, judged := range []struct {
		name string
		rule access.Rule
	}{{"reads", orgModels.OrganizationMemberReaders}, {"writes", orgModels.OrganizationMemberWriters}} {
		scoped := agreement.AssertScopeAgreesWithAllows(t, judged.name, judged.rule, callers)
		for _, user := range OrganizationMemberRuleUsers {
			rows := []string{}
			for _, id := range scoped[w.User(user)] {
				rows = append(rows, labels[id])
			}
			slices.Sort(rows)
			got[user][judged.name] = rows
		}
	}
	every := []string{"live/classmate", "live/comanager", "live/learner", "live/manager", "live/offboarded", "live/owner", "live/teacher"}
	current := []string{"live/classmate", "live/comanager", "live/learner", "live/manager", "live/owner", "live/teacher"}
	staffAnd := func(own string) []string {
		return slices.Sorted(slices.Values([]string{own, "live/comanager", "live/manager", "live/owner", "live/teacher"}))
	}
	require.Equal(t, map[string]map[string][]string{
		"":                {"reads": {}, "writes": {}},
		"owner":           {"reads": append([]string{"gone/owner"}, every...), "writes": every}, // their own row of a deleted organization stays readable
		"manager":         {"reads": append([]string{"gone/manager"}, every...), "writes": every},
		"teacher":         {"reads": current, "writes": {}},
		"comanager":       {"reads": current, "writes": {}},
		"learner":         {"reads": staffAnd("live/learner"), "writes": {}},
		"classmate":       {"reads": staffAnd("live/classmate"), "writes": {}},
		"offboarded":      {"reads": {}, "writes": {}},
		"rowless-owner":   {"reads": {}, "writes": {}},                          // owner_user_id alone grants nothing: the membership row is the one truth
		"rowless-learner": {"reads": {"rowless/rowless-learner"}, "writes": {}}, // Rowless has no staff row
		"outsider":        {"reads": {}, "writes": {}},
	}, got)
}
