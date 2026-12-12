package entityManagement_tests

import (
	"fmt"
	"os"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The owner rule writes dialect-specific SQL for array owners; SQLite covers
// the rest of the suite, this checks the PostgreSQL form where one is reachable.
func TestOwnerRule_OnPostgres_ScopesScalarAndArrayOwners(t *testing.T) {
	env := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fallback
	}
	dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		env("POSTGRES_HOST", "localhost"), env("POSTGRES_PORT", "5432"),
		env("POSTGRES_USER", "postgres"), env("POSTGRES_PASSWORD", "postgres"), env("POSTGRES_DB", "ocf_test"))
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Skipf("PostgreSQL not available: %v. Set POSTGRES_HOST to run this test.", err)
	}
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, tx.Migrator().CreateTable(&ReadRuleNote{}))
	seedReadRuleNote(t, tx, "user-A", "A one")
	seedReadRuleNote(t, tx, "user-B", "B one")

	for _, field := range []string{"AuthorID", "OwnerIDs"} {
		var notes []ReadRuleNote
		joined := tx.Model(&ReadRuleNote{}).Joins("JOIN read_rule_notes AS twin ON twin.id = read_rule_notes.id")
		require.NoError(t, rules.Owner(field).Scope(joined, access.Caller{UserID: "user-A"}).Find(&notes).Error, field)
		require.Len(t, notes, 1, field)
		assert.Equal(t, "A one", notes[0].Label, field)
	}
}
