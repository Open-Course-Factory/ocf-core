package scenarios_test

// The recipe hash is stored, and builds are found by it. When a deploy
// changes what goes into a recipe (the script prelude every build bakes), the
// startup pass re-keys every template, so the build sweep replaces the builds
// of the old recipes on its own.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/initialization"
	"soli/formations/src/scenarios/models"
)

func TestRefreshRecipeHashes_RekeysAStaleStoredHash(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "lab", teacher, &orgID, false)
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", lab.MachineTemplateID).
		UpdateColumn("recipe_hash", "0123456789abcdef").Error)

	require.NoError(t, initialization.RefreshRecipeHashes(db))

	stored := reloadTemplate(t, db, *lab.MachineTemplateID)
	assert.Equal(t, recipeOf(withImages(t, stored)), stored.RecipeHash)
}
