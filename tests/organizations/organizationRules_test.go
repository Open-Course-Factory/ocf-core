package organizations_tests

import (
	"testing"

	groupModels "soli/formations/src/groups/models"
	testTools "soli/formations/tests/testTools"

	"github.com/stretchr/testify/require"
)

// The organization rules' read scope and their answer on loaded rows agree for
// every caller, a deleted organization and an owner without a membership row
// included (the PostgreSQL twin is tests/entityRulesPostgres/organizationRules_test.go).
func TestOrganizationRules_ScopeAndAllows_AgreeOnEveryOrganization(t *testing.T) {
	db := newOrgRoleCapDB(t)
	testTools.AssertOrganizationRulesAgree(t, db, testTools.SeedOrganizationRuleWorld(t, db, ""))
}

// The member row rules' read scope and their answer on loaded rows agree for
// every caller (the PostgreSQL twin is
// tests/entityRulesPostgres/organizationMemberReadRule_test.go).
func TestOrganizationMemberRules_ScopeAndAllows_AgreeOnEveryMemberRow(t *testing.T) {
	db := newOrgRoleCapDB(t)
	require.NoError(t, db.AutoMigrate(&groupModels.ClassGroup{}, &groupModels.GroupMember{}))
	testTools.AssertOrganizationMemberRulesAgree(t, db, testTools.SeedOrganizationMemberRuleWorld(t, db, ""))
}
