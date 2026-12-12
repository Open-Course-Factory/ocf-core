//go:build integration

// Package entityRulesPostgres_tests checks the PostgreSQL-only SQL of the
// entity rules. It is integration-tagged, so test:unit (no PostgreSQL) skips
// it, and imports nothing that needs the generated swagger docs, so CI's
// test:auth job, which has postgres-test but no docs, can run it.
package entityRulesPostgres_tests

import (
	"os"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	entityManagementModels "soli/formations/src/entityManagement/models"
	testTools "soli/formations/tests/testTools"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type ownedNote struct {
	entityManagementModels.BaseModel
	AuthorID string
	Label    string
}

// An unreachable database fails the test when POSTGRES_HOST is set, so CI
// cannot pass it by skipping.
func TestOwnerRule_OnPostgres_ScopesScalarAndArrayOwnersExactly(t *testing.T) {
	if os.Getenv("POSTGRES_HOST") == "" {
		t.Skip("POSTGRES_HOST not set")
	}
	db, err := gorm.Open(postgres.Open(testTools.PostgresDSN()), &gorm.Config{})
	require.NoError(t, err)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, tx.Migrator().CreateTable(&ownedNote{}))
	for _, owner := range []string{"user-A", "user-B", "USER-A"} {
		require.NoError(t, tx.Create(&ownedNote{BaseModel: entityManagementModels.BaseModel{OwnerIDs: pq.StringArray{owner}}, AuthorID: owner, Label: owner}).Error)
	}

	for _, field := range []string{"AuthorID", "OwnerIDs"} {
		for caller, want := range map[string][]string{"user-A": {"user-A"}, "user_A": {}} {
			var notes []ownedNote
			joined := tx.Model(&ownedNote{}).Joins("JOIN owned_notes AS twin ON twin.id = owned_notes.id")
			require.NoError(t, rules.Owner(field).Scope(joined, access.Caller{UserID: caller}).Find(&notes).Error, field)
			labels := []string{}
			for _, note := range notes {
				labels = append(labels, note.Label)
			}
			assert.Equal(t, want, labels, "%s, caller %s", field, caller)
		}
	}
}
