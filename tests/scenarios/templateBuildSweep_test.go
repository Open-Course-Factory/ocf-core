package scenarios_test

// The sweep deletes the builds of recipes no live template asks for any more,
// on the terminal server first, then their record.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func templateWithRecipe(t *testing.T, db *gorm.DB, name, script string, prebuild bool) models.MachineTemplate {
	t.Helper()
	template := models.MachineTemplate{Name: name, InstanceType: "S", SetupScript: script, Prebuild: prebuild}
	require.NoError(t, db.Create(&template).Error)
	template = reloadTemplate(t, db, template.ID)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildReady, ""))
	return template
}

func TestTemplateBuildSweep_DeletesOnlyTheBuildsNoTemplateAsksFor(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	kept := templateWithRecipe(t, db, "kept", "echo kept", true)
	deletedTemplate := templateWithRecipe(t, db, "deleted", "echo deleted", true)
	require.NoError(t, db.Delete(&deletedTemplate).Error)
	switchedOff := templateWithRecipe(t, db, "no-prebuild", "echo off", false)
	still := templateWithRecipe(t, db, "still-building", "echo still", true)
	require.NoError(t, db.Delete(&still).Error)
	fake.running["b1/"+still.RecipeHash] = true

	services.NewTemplateBuildService(db).SweepUnneededBuilds()

	assert.ElementsMatch(t, []string{"b1/" + deletedTemplate.RecipeHash, "b1/" + switchedOff.RecipeHash}, fake.deleted)
	assert.Len(t, storedBuilds(db, kept.RecipeHash), 1)
	assert.Empty(t, storedBuilds(db, deletedTemplate.RecipeHash))
	assert.Empty(t, storedBuilds(db, switchedOff.RecipeHash))
	assert.Len(t, storedBuilds(db, still.RecipeHash), 1, "a running build waits for the next sweep")
}

// A frozen copy shares its original's recipe: its labs keep the build.
func TestTemplateBuildSweep_RecipeAFrozenCopyStillHas_Kept(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	original := templateWithRecipe(t, db, "router", "echo v1", true)
	frozen := original.MachineCopy()
	frozen.Name = "router-frozen"
	require.NoError(t, db.Create(frozen).Error)
	require.NoError(t, db.Delete(&original).Error)

	services.NewTemplateBuildService(db).SweepUnneededBuilds()

	assert.Empty(t, fake.deleted)
	assert.Len(t, storedBuilds(db, original.RecipeHash), 1)
}
