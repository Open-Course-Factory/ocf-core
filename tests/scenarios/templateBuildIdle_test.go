package scenarios_test

// A prebuilt image costs disk on every backend. The sweep frees the builds of
// a template nothing has used for a month; the template itself stays, and a
// later run or save brings its build back.

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func daysAgo(days int) time.Time { return time.Now().AddDate(0, 0, -days) }

// templateLastWritten backdates the template's last write.
func templateLastWritten(t *testing.T, db *gorm.DB, template models.MachineTemplate, at time.Time) {
	t.Helper()
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", template.ID).UpdateColumn("updated_at", at).Error)
}

// labRunOn gives template a live lab with one run started at startedAt.
func labRunOn(t *testing.T, db *gorm.DB, template models.MachineTemplate, startedAt time.Time) {
	t.Helper()
	lab := models.Scenario{Name: "lab-" + uuid.NewString()[:8], Title: "Lab", CreatedByID: "teacher",
		Machines: []models.ScenarioMachine{{Order: models.MainMachineOrder, MachineTemplateID: template.ID}}}
	require.NoError(t, db.Create(&lab).Error)
	require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: lab.ID, UserID: "learner", Status: "completed", StartedAt: startedAt}).Error)
}

func TestTemplateBuildSweep_TemplateUnusedForAMonth_BuildFreedTemplateKept(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := templateWithRecipe(t, db, "idle", "echo idle", true)
	labRunOn(t, db, template, daysAgo(31))
	templateLastWritten(t, db, template, daysAgo(31))

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Equal(t, []string{"b1/" + template.RecipeHash}, fake.deleted)
	assert.Empty(t, storedBuilds(db, template.RecipeHash))
	assert.Empty(t, fake.requested(), "an idle template is not rebuilt by the same sweep")
	assert.Equal(t, template.ID, reloadTemplate(t, db, template.ID).ID)
}

func TestTemplateBuildSweep_TemplateRunThisMonth_BuildKept(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := templateWithRecipe(t, db, "busy", "echo busy", true)
	labRunOn(t, db, template, daysAgo(10))
	templateLastWritten(t, db, template, daysAgo(31))

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Empty(t, fake.deleted)
	assert.Len(t, storedBuilds(db, template.RecipeHash), 1)
}

// A template saved with Prebuild on has no run yet: its first build is not
// freed before anyone could launch it.
func TestTemplateBuildSweep_TemplateSavedThisMonthNeverRun_BuildKept(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := templateWithRecipe(t, db, "new", "echo new", true)
	templateLastWritten(t, db, template, daysAgo(2))

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Empty(t, fake.deleted)
	assert.Len(t, storedBuilds(db, template.RecipeHash), 1)
}

// Builds belong to the recipe: a frozen copy run this month keeps the build
// its idle original shares.
func TestTemplateBuildSweep_IdleOriginalOfARunFrozenCopy_BuildKept(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	original := templateWithRecipe(t, db, "router", "echo v1", true)
	frozen := original.MachineCopy()
	frozen.Name = "router-frozen"
	require.NoError(t, db.Create(frozen).Error)
	labRunOn(t, db, *frozen, daysAgo(3))
	templateLastWritten(t, db, original, daysAgo(40))
	templateLastWritten(t, db, *frozen, daysAgo(40))

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Empty(t, fake.deleted)
	assert.Len(t, storedBuilds(db, original.RecipeHash), 1)
}
