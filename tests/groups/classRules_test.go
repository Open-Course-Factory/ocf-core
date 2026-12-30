package groups_tests

import (
	"testing"

	access "soli/formations/src/auth/access"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	testTools "soli/formations/tests/testTools"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Each class rule answers in two forms, Scope (SQL, for the list, GET /:id and
// includes) and AdmitsIn (loaded rows, for the write hooks). They must agree on
// every class for every caller, or a caller could write a class they cannot
// read, or the reverse. Who passes each rule is pinned over HTTP by the
// groups and organizations rights matrix (tests/authorization).
func TestClassRules_ScopeAndAllows_AgreeOnEveryClass(t *testing.T) {
	db := seedClassRuleWorld(t)
	var classes []groupModels.ClassGroup
	require.NoError(t, db.Find(&classes).Error)
	loaded := make([]any, len(classes))
	for i := range classes {
		loaded[i] = &classes[i]
	}

	agreement := testTools.RuleAgreement{
		DB: db, Query: func() *gorm.DB { return db.Model(&groupModels.ClassGroup{}) }, IDColumn: "class_groups.id",
		Rows: loaded, IDOf: func(row any) uuid.UUID { return row.(*groupModels.ClassGroup).ID },
	}
	for name, rule := range map[string]access.Rule{
		"readers": groupModels.ClassReaders, "managers": groupModels.ClassManagers, "deleters": groupModels.ClassDeleters,
	} {
		agreement.AssertScopeAgreesWithAllows(t, name, rule, classRuleCallers())
	}
}

func TestRosterRules_ScopeAndAllows_AgreeOnEveryRosterRow(t *testing.T) {
	db := seedClassRuleWorld(t)
	var members []groupModels.GroupMember
	require.NoError(t, db.Find(&members).Error)
	loaded := make([]any, len(members))
	for i := range members {
		loaded[i] = &members[i]
	}

	agreement := testTools.RuleAgreement{
		DB: db, Query: func() *gorm.DB { return db.Model(&groupModels.GroupMember{}) }, IDColumn: "group_members.id",
		Rows: loaded, IDOf: func(row any) uuid.UUID { return row.(*groupModels.GroupMember).ID },
	}
	read := agreement.AssertScopeAgreesWithAllows(t, "readers", groupModels.RosterReaders, classRuleCallers())
	agreement.AssertScopeAgreesWithAllows(t, "writers", groupModels.RosterWriters, classRuleCallers())

	// A deleted class's roster keeps reading its rows, as under the
	// membership read scope; its organization's managers do not.
	var deletedClassRows []uuid.UUID
	require.NoError(t, db.Model(&groupModels.GroupMember{}).
		Where("group_id IN (?)", db.Unscoped().Model(&groupModels.ClassGroup{}).Select("id").Where("name = ?", "class-deleted")).
		Pluck("id", &deletedClassRows).Error)
	require.Len(t, deletedClassRows, 2)
	assert.Subset(t, read["learner"], deletedClassRows)
	assert.NotContains(t, read["org-manager"], deletedClassRows[0])
	assert.NotContains(t, read["org-manager"], deletedClassRows[1])

	// The class itself stays unreadable to them, even loaded unscoped.
	var deletedClass groupModels.ClassGroup
	require.NoError(t, db.Unscoped().First(&deletedClass, "name = ?", "class-deleted").Error)
	allowed, err := access.AdmitsIn(db, groupModels.ClassReaders, access.Caller{UserID: "learner", Roles: []string{access.RoleMember}}, []any{&deletedClass})
	require.NoError(t, err)
	assert.Equal(t, []bool{false}, allowed)
}

func classRuleCallers() []access.Caller {
	var callers []access.Caller
	for _, user := range []string{"", "creator", "co-manager", "learner", "removed", "org-owner", "org-manager", "offboarded", "outsider"} {
		callers = append(callers, access.Caller{UserID: user, Roles: []string{access.RoleMember}})
	}
	return callers
}

// seedClassRuleWorld holds a class with every kind of roster row, a group
// inside it, a class with no organization and a learner, one of a deleted
// organization, and a deleted class, whose roster rows stay.
func seedClassRuleWorld(t *testing.T) *gorm.DB {
	t.Helper()
	db := classArchiveDB(t)
	org := seedOrganization(t, db, "org-owner")
	seedOrgMember(t, db, org.ID, "org-owner", orgModels.OrgRoleOwner, true)
	seedOrgMember(t, db, org.ID, "org-manager", orgModels.OrgRoleManager, true)
	seedOrgMember(t, db, org.ID, "offboarded", orgModels.OrgRoleManager, false)
	gone := seedOrganization(t, db, "org-owner")
	seedOrgMember(t, db, gone.ID, "org-manager", orgModels.OrgRoleManager, true)

	classA := seedClass(t, db, "class-a", "creator", &org.ID)
	seedClassMember(t, db, classA.ID, "creator", groupModels.GroupMemberRoleOwner)
	seedClassMember(t, db, classA.ID, "co-manager", groupModels.GroupMemberRoleManager)
	seedClassMember(t, db, classA.ID, "learner", groupModels.GroupMemberRoleMember)
	seedClassMember(t, db, classA.ID, "removed", groupModels.GroupMemberRoleManager)
	require.NoError(t, db.Model(&groupModels.GroupMember{}).Where("user_id = ?", "removed").Update("is_active", false).Error)
	classSub := seedClass(t, db, "class-sub", "creator", &org.ID)
	require.NoError(t, db.Model(&classSub).Update("parent_group_id", classA.ID).Error)
	seedClassMember(t, db, classSub.ID, "learner", groupModels.GroupMemberRoleMember)
	classLoose := seedClass(t, db, "class-loose", "creator", nil)
	seedClassMember(t, db, classLoose.ID, "learner", groupModels.GroupMemberRoleMember)
	classGone := seedClass(t, db, "class-gone", "creator", &gone.ID)
	seedClassMember(t, db, classGone.ID, "learner", groupModels.GroupMemberRoleMember)
	require.NoError(t, db.Delete(&gone).Error)
	classDeleted := seedClass(t, db, "class-deleted", "creator", &org.ID)
	seedClassMember(t, db, classDeleted.ID, "learner", groupModels.GroupMemberRoleMember)
	seedClassMember(t, db, classDeleted.ID, "co-manager", groupModels.GroupMemberRoleManager)
	require.NoError(t, db.Delete(&classDeleted).Error)
	return db
}
