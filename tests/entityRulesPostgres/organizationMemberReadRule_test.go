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

// The organization member read rule (tests/organizations covers every read
// path on SQLite) is raw SQL with correlated subqueries: this runs it on
// PostgreSQL for each kind of caller.
func TestOrganizationMemberReadRule_OnPostgres_EachCallerReadsItsRows(t *testing.T) {
	if os.Getenv("POSTGRES_HOST") == "" {
		t.Skip("POSTGRES_HOST not set")
	}
	db, err := gorm.Open(postgres.Open(testTools.PostgresDSN()), &gorm.Config{})
	require.NoError(t, err)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, tx.AutoMigrate(&orgModels.Organization{}, &orgModels.OrganizationMember{}, &groupModels.ClassGroup{}, &groupModels.GroupMember{}))

	suffix := uuid.NewString()[:8]
	org := orgModels.Organization{Name: "rule-org-" + suffix, DisplayName: "Rule org", OwnerUserID: "owner-1", OrganizationType: orgModels.OrgTypeTeam, MaxGroups: 10, MaxMembers: 10, IsActive: true}
	require.NoError(t, tx.Omit("Members", "Groups").Create(&org).Error)
	for userID, role := range map[string]string{
		"owner-1": access.RoleOwner, "manager-1": access.RoleManager, "teacher-1": access.RoleTeacher,
		"learner-1": access.RoleMember, "classmate-1": access.RoleMember, "comanager-1": access.RoleMember, "former-1": access.RoleMember,
	} {
		member := orgModels.OrganizationMember{OrganizationID: org.ID, UserID: userID, Role: orgModels.OrganizationMemberRole(role), IsActive: userID != "former-1"}
		require.NoError(t, tx.Create(&member).Error)
		if userID == "former-1" {
			require.NoError(t, tx.Model(&member).Update("is_active", false).Error)
		}
	}
	class := groupModels.ClassGroup{Name: "rule-class-" + suffix, DisplayName: "Rule class", OwnerUserID: "teacher-1", OrganizationID: &org.ID, MaxMembers: 10}
	require.NoError(t, tx.Omit("Members", "SubGroups", "ParentGroup").Create(&class).Error)
	require.NoError(t, tx.Create(&groupModels.GroupMember{GroupID: class.ID, UserID: "comanager-1", Role: groupModels.GroupMemberRoleManager, IsActive: true}).Error)

	current := []string{"owner-1", "manager-1", "teacher-1", "learner-1", "classmate-1", "comanager-1"}
	for caller, want := range map[string][]string{
		"learner-1":   {"learner-1", "owner-1", "manager-1", "teacher-1", "comanager-1"},
		"teacher-1":   current,
		"comanager-1": current,
		"manager-1":   append(current, "former-1"),
		"former-1":    {},
	} {
		condition, args := orgModels.MemberRowsReadableBy(tx.Session(&gorm.Session{NewDB: true}), caller, "organization_members")
		var read []string
		require.NoError(t, tx.Model(&orgModels.OrganizationMember{}).Where("organization_id = ?", org.ID).Where(condition, args...).Pluck("user_id", &read).Error, caller)
		assert.ElementsMatch(t, want, read, caller)
	}
}
