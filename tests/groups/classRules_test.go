package groups_tests

import (
	"testing"

	access "soli/formations/src/auth/access"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	testTools "soli/formations/tests/testTools"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Each class rule answers in two forms, Scope (SQL, for the list, GET /:id and
// includes) and AdmitsIn (loaded rows, for the write hooks). They must agree on
// every class for every caller, or a caller could write a class they cannot
// read, or the reverse. Who passes each rule is pinned over HTTP by the
// groups and organizations rights matrix (tests/authorization).
func TestClassRules_ScopeAndAllows_AgreeOnEveryClass(t *testing.T) {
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
	seedClass(t, db, "class-loose", "creator", nil)
	classGone := seedClass(t, db, "class-gone", "creator", &gone.ID)
	seedClassMember(t, db, classGone.ID, "learner", groupModels.GroupMemberRoleMember)
	require.NoError(t, db.Delete(&gone).Error)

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
	var callers []access.Caller
	for _, user := range []string{"", "creator", "co-manager", "learner", "removed", "org-owner", "org-manager", "offboarded", "outsider"} {
		callers = append(callers, access.Caller{UserID: user, Roles: []string{access.RoleMember}})
	}
	for name, rule := range map[string]access.Rule{
		"readers": groupModels.ClassReaders, "managers": groupModels.ClassManagers, "deleters": groupModels.ClassDeleters,
	} {
		agreement.AssertScopeAgreesWithAllows(t, name, rule, callers)
	}
}
