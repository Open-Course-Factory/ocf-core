//go:build integration

package entityRulesPostgres_tests

import (
	"os"
	"testing"

	access "soli/formations/src/auth/access"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	testTools "soli/formations/tests/testTools"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The class rules on PostgreSQL: their read scope keeps the classes each
// caller reads, and agrees with their answer on loaded rows (the SQLite twin
// is tests/groups/classRules_test.go).
func TestClassRules_OnPostgres_ScopeAndAllowsAgree(t *testing.T) {
	if os.Getenv("POSTGRES_HOST") == "" {
		t.Skip("POSTGRES_HOST not set")
	}
	db, err := gorm.Open(postgres.Open(testTools.PostgresDSN()), &gorm.Config{})
	require.NoError(t, err)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, tx.AutoMigrate(&orgModels.Organization{}, &orgModels.OrganizationMember{}, &groupModels.ClassGroup{}, &groupModels.GroupMember{}))

	suffix := uuid.NewString()[:8]
	newOrg := func(name string) orgModels.Organization {
		org := orgModels.Organization{Name: name + "-" + suffix, DisplayName: name, OwnerUserID: "owner-1", OrganizationType: orgModels.OrgTypeTeam, MaxMembers: 10, IsActive: true}
		require.NoError(t, tx.Omit("Members", "Groups").Create(&org).Error)
		return org
	}
	newClass := func(name string, org *uuid.UUID, parent *uuid.UUID) groupModels.ClassGroup {
		class := groupModels.ClassGroup{Name: name + "-" + suffix, DisplayName: name, OwnerUserID: "creator-1", OrganizationID: org, ParentGroupID: parent, MaxMembers: 10}
		require.NoError(t, tx.Omit("Members", "SubGroups", "ParentGroup").Create(&class).Error)
		return class
	}
	enrol := func(class uuid.UUID, user string, role groupModels.GroupMemberRole) groupModels.GroupMember {
		member := groupModels.GroupMember{GroupID: class, UserID: user, Role: role, IsActive: true}
		require.NoError(t, tx.Create(&member).Error)
		return member
	}
	org, gone := newOrg("class-rule-org"), newOrg("class-rule-gone")
	require.NoError(t, tx.Create(&orgModels.OrganizationMember{OrganizationID: org.ID, UserID: "manager-1", Role: orgModels.OrgRoleManager, IsActive: true}).Error)
	classA := newClass("class-a", &org.ID, nil)
	classSub := newClass("class-sub", &org.ID, &classA.ID)
	classLoose := newClass("class-loose", nil, nil)
	classGone := newClass("class-gone", &gone.ID, nil)
	enrol(classA.ID, "comanager-1", groupModels.GroupMemberRoleManager)
	enrol(classA.ID, "learner-1", groupModels.GroupMemberRoleMember)
	enrol(classGone.ID, "learner-1", groupModels.GroupMemberRoleMember)
	removed := enrol(classA.ID, "removed-1", groupModels.GroupMemberRoleManager)
	require.NoError(t, tx.Model(&removed).Update("is_active", false).Error)
	require.NoError(t, tx.Delete(&gone).Error)

	classes := []groupModels.ClassGroup{classA, classSub, classLoose, classGone}
	loaded := make([]any, len(classes))
	ids := make([]uuid.UUID, len(classes))
	for i := range classes {
		loaded[i], ids[i] = &classes[i], classes[i].ID
	}
	agreement := testTools.RuleAgreement{
		DB: tx, Query: func() *gorm.DB { return tx.Model(&groupModels.ClassGroup{}).Where("class_groups.id IN ?", ids) }, IDColumn: "class_groups.id",
		Rows: loaded, IDOf: func(row any) uuid.UUID { return row.(*groupModels.ClassGroup).ID },
	}

	readable := map[string][]uuid.UUID{
		"creator-1":   {classSub.ID}, // no roster row here: the creator reads only the group of the class they manage
		"comanager-1": {classA.ID, classSub.ID},
		"learner-1":   {classA.ID, classGone.ID}, // a roster row reads a class of a deleted organization too
		"manager-1":   {classA.ID, classSub.ID},
		"removed-1":   {},
		"outsider-1":  {},
	}
	var callers []access.Caller
	for user := range readable {
		callers = append(callers, access.Caller{UserID: user, Roles: []string{access.RoleMember}})
	}
	read := agreement.AssertScopeAgreesWithAllows(t, "readers", groupModels.ClassReaders, callers)
	for user, want := range readable {
		assert.ElementsMatch(t, want, read[user], user)
	}
	agreement.AssertScopeAgreesWithAllows(t, "managers", groupModels.ClassManagers, callers)
	agreement.AssertScopeAgreesWithAllows(t, "deleters", groupModels.ClassDeleters, callers)
}
