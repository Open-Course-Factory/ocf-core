package organizations_tests

import (
	"testing"

	testTools "soli/formations/tests/testTools"
)

// The organization rules' read scope and their answer on loaded rows agree for
// every caller, a deleted organization and an owner without a membership row
// included (the PostgreSQL twin is tests/entityRulesPostgres/organizationRules_test.go).
func TestOrganizationRules_ScopeAndAllows_AgreeOnEveryOrganization(t *testing.T) {
	db := newOrgRoleCapDB(t)
	testTools.AssertOrganizationRulesAgree(t, db, testTools.SeedOrganizationRuleWorld(t, db, ""))
}
