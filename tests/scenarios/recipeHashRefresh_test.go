package scenarios_test

// The recipe hash is stored, and builds are found by it. When a deploy
// changes what goes into a recipe (the script prelude every build bakes), the
// startup pass re-keys every template, so the build sweep replaces the builds
// of the old recipes on its own.

import (
	"testing"

	"gorm.io/gorm"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/initialization"
	"soli/formations/src/scenarios/models"
)

func TestRefreshRecipeHashes_RekeysAStaleStoredHash(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "lab", teacher, &orgID, false)
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", lab.MainMachine().MachineTemplateID).
		UpdateColumn("recipe_hash", "0123456789abcdef").Error)

	require.NoError(t, initialization.RefreshRecipeHashes(db))

	stored := reloadTemplate(t, db, lab.MainMachine().MachineTemplateID)
	assert.Equal(t, recipeOf(withImages(t, stored)), stored.RecipeHash)
}

// Every start runs the pass: once the hashes are current it writes nothing.
func TestRefreshRecipeHashes_SecondRunWritesNothing(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	makeScenario(t, db, "lab", teacher, &orgID, false)
	require.NoError(t, initialization.RefreshRecipeHashes(db))

	writes := countTemplateUpdates(t, db)
	require.NoError(t, initialization.RefreshRecipeHashes(db))

	assert.Zero(t, *writes)
}

// countTemplateUpdates counts the UPDATEs sent to machine_templates from now
// until the test ends.
func countTemplateUpdates(t *testing.T, db *gorm.DB) *int {
	t.Helper()
	writes := new(int)
	const name = "test:count_template_updates"
	require.NoError(t, db.Callback().Update().After("gorm:update").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "machine_templates" {
			*writes++
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Update().Remove(name) })
	return writes
}
