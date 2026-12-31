//go:build integration

package entityRulesPostgres_tests

import (
	"os"
	"testing"

	orgModels "soli/formations/src/organizations/models"
	testTools "soli/formations/tests/testTools"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The organization rules on PostgreSQL: their read scope keeps the
// organizations each caller reads, manages and owns, and agrees with their
// answer on loaded rows, a deleted organization included (the SQLite twin is
// tests/organizations/organizationRules_test.go).
func TestOrganizationRules_OnPostgres_ScopeAndAllowsAgree(t *testing.T) {
	if os.Getenv("POSTGRES_HOST") == "" {
		t.Skip("POSTGRES_HOST not set")
	}
	db, err := gorm.Open(postgres.Open(testTools.PostgresDSN()), &gorm.Config{})
	require.NoError(t, err)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, tx.AutoMigrate(&orgModels.Organization{}, &orgModels.OrganizationMember{}))

	testTools.AssertOrganizationRulesAgree(t, tx, testTools.SeedOrganizationRuleWorld(t, tx, "-"+uuid.NewString()[:8]))
}
