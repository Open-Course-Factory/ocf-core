//go:build integration

package entityRulesPostgres_tests

import (
	"os"
	"testing"

	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	testTools "soli/formations/tests/testTools"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The member row rules on PostgreSQL: their read scope keeps the rows each
// caller reads and writes, and agrees with their answer on loaded rows, a
// deleted organization's included (the SQLite twin is
// TestOrganizationMemberRules_ScopeAndAllows_AgreeOnEveryMemberRow).
func TestOrganizationMemberRules_OnPostgres_ScopeAndAllowsAgree(t *testing.T) {
	if os.Getenv("POSTGRES_HOST") == "" {
		t.Skip("POSTGRES_HOST not set")
	}
	db, err := gorm.Open(postgres.Open(testTools.PostgresDSN()), &gorm.Config{})
	require.NoError(t, err)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, tx.AutoMigrate(&orgModels.Organization{}, &orgModels.OrganizationMember{}, &groupModels.ClassGroup{}, &groupModels.GroupMember{}))

	testTools.AssertOrganizationMemberRulesAgree(t, tx, testTools.SeedOrganizationMemberRuleWorld(t, tx, "-"+uuid.NewString()[:8]))
}
