package scenarios_test

// The sweep deletes the builds of recipes no live template asks for any more,
// on the terminal server first, then their record.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	configModels "soli/formations/src/configuration/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	ttServices "soli/formations/src/terminalTrainer/services"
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

	services.NewTemplateBuildService(db).SweepBuilds()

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

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Empty(t, fake.deleted)
	assert.Len(t, storedBuilds(db, original.RecipeHash), 1)
}

// A freeze keeps the recipe: the labs on the frozen copy keep copying the
// build they had.
func TestFreeze_FrozenCopyKeepsTheRecipeAndPrebuild(t *testing.T) {
	db := freshTestDB(t)
	original := models.MachineTemplate{Name: "router", InstanceType: "S", SetupScript: "echo v1", Prebuild: true,
		CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "debian-12"}}}
	require.NoError(t, db.Create(&original).Error)
	original = reloadTemplate(t, db, original.ID)
	lab := makeScenario(t, db, "lab", "a", nil, false)
	pointLabAt(t, db, lab, original.ID)

	_, err := models.FreezeForItsLabs(db, &original, time.Now())
	require.NoError(t, err)

	frozen := reloadTemplate(t, db, labTemplateID(t, db, lab.ID))
	assert.Equal(t, original.RecipeHash, frozen.RecipeHash)
	assert.True(t, frozen.Prebuild)
}

// One record per recipe and backend, the latest answer kept: the upsert must
// hold on Postgres as on SQLite.
func runRecordTemplateBuildContract(t *testing.T, db *gorm.DB) {
	require.NoError(t, db.AutoMigrate(&models.TemplateBuild{}))
	require.NoError(t, models.RecordTemplateBuild(db, "0123456789abcdef", "b1", models.TemplateBuildBuilding, "Starting"))
	require.NoError(t, models.RecordTemplateBuild(db, "0123456789abcdef", "b1", models.TemplateBuildReady, "Template is ready"))

	builds, err := models.TemplateBuildsOf(db, "0123456789abcdef")
	require.NoError(t, err)
	require.Len(t, builds, 1)
	assert.Equal(t, models.TemplateBuildReady, builds[0].Status)
	assert.Equal(t, "Template is ready", builds[0].Message)

	layer := models.TemplateLayer{File: "stack/layer.erofs", Size: 3_000_000_000, On: []string{"ba5e", "0e7"}}
	require.NoError(t, models.RecordTemplateLayer(db, "0123456789abcdef", "browser/stack", models.TemplateBuildReady, "", layer))
	ready, err := models.ReadyTemplateBuild(db, "0123456789abcdef", "browser")
	require.NoError(t, err)
	require.NotNil(t, ready)
	assert.Equal(t, layer, ready.Layer)
	require.NoError(t, db.Unscoped().Delete(ready).Error)

	// A rebuild starts the build's age over: buildMaxAge counts from it.
	require.NoError(t, db.Model(&models.TemplateBuild{}).Where("hash = ?", "0123456789abcdef").
		UpdateColumn("created_at", time.Now().AddDate(0, 0, -40)).Error)
	require.NoError(t, models.RecordTemplateBuild(db, "0123456789abcdef", "b1", models.TemplateBuildBuilding, "Starting"))
	builds, err = models.TemplateBuildsOf(db, "0123456789abcdef")
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), builds[0].CreatedAt, time.Minute)

	// Any other state keeps it.
	require.NoError(t, db.Model(&models.TemplateBuild{}).Where("hash = ?", "0123456789abcdef").
		UpdateColumn("created_at", time.Now().AddDate(0, 0, -40)).Error)
	require.NoError(t, models.RecordTemplateBuild(db, "0123456789abcdef", "b1", models.TemplateBuildReady, "Template is ready"))
	builds, err = models.TemplateBuildsOf(db, "0123456789abcdef")
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, -40), builds[0].CreatedAt, time.Minute)
}

func TestRecordTemplateBuild_SQLite(t *testing.T) {
	runRecordTemplateBuildContract(t, memorySQLite(t))
}

func TestRecordTemplateBuild_Postgres(t *testing.T) {
	runRecordTemplateBuildContract(t, postgresSchema(t))
}

func prebuiltTemplateWithoutBuilds(t *testing.T, db *gorm.DB) models.MachineTemplate {
	t.Helper()
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := models.MachineTemplate{Name: "web", OrganizationID: &orgID, CreatedByID: author, InstanceType: "S", OsType: "deb", SetupScript: "apt-get install -y nginx", Prebuild: true,
		CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "debian-12"}}}
	require.NoError(t, db.Create(&template).Error)
	return reloadTemplate(t, db, template.ID)
}

// B4: a recipe a template asks for gets its builds even when no save asked:
// a lab-side edit or a re-import changed it, or a backend connected later.
func TestTemplateBuildSweep_NeededRecipeWithoutABuild_Requested(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := prebuiltTemplateWithoutBuilds(t, db)

	services.NewTemplateBuildService(db).SweepBuilds()

	requests := fake.requested()
	require.Len(t, requests, 1, "b1 only: b2 is not connected")
	assert.Equal(t, template.RecipeHash, requests[0].Hash)
	assert.Equal(t, models.TemplateBuildBuilding, storedBuilds(db, template.RecipeHash)[0].Status)
}

func TestTemplateBuildSweep_FailedBuild_RetriedAfterAnHourOnly(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := prebuiltTemplateWithoutBuilds(t, db)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildError, "apt failed"))

	services.NewTemplateBuildService(db).SweepBuilds()
	assert.Empty(t, fake.requested(), "a fresh failure waits")

	require.NoError(t, db.Model(&models.TemplateBuild{}).Where("hash = ?", template.RecipeHash).
		UpdateColumn("updated_at", time.Now().Add(-2*time.Hour)).Error)
	services.NewTemplateBuildService(db).SweepBuilds()
	assert.Len(t, fake.requested(), 1)
}

func TestTemplateBuildSweep_SwitchOff_NothingRequested(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, false)
	prebuiltTemplateWithoutBuilds(t, db)

	services.NewTemplateBuildService(db).SweepBuilds()
	assert.Empty(t, fake.requested())
}

// B8: a backend removed from the terminal server takes its builds with it.
func TestTemplateBuildSweep_BackendRemoved_ItsBuildRecordsDropped(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	template := prebuiltTemplateWithoutBuilds(t, db)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "gone", models.TemplateBuildReady, ""))
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b2", models.TemplateBuildReady, ""))

	services.NewTemplateBuildService(db).SweepBuilds()

	var backends []string
	for _, build := range storedBuilds(db, template.RecipeHash) {
		backends = append(backends, build.Backend)
	}
	assert.Equal(t, []string{"b2"}, backends, "a disconnected backend is still a backend")
	assert.Empty(t, fake.deleted, "there is no server left to ask")
}

// R5: a build older than 30 days is rebuilt, so security updates reach the
// runs that copy it.
func TestTemplateBuildSweep_BuildOlderThanAMonth_Rebuilt(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := prebuiltTemplateWithoutBuilds(t, db)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildReady, ""))
	require.NoError(t, db.Model(&models.TemplateBuild{}).Where("hash = ?", template.RecipeHash).
		UpdateColumn("created_at", time.Now().AddDate(0, 0, -31)).Error)

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Equal(t, []string{"b1/" + template.RecipeHash}, fake.deleted)
	require.Len(t, fake.requested(), 1)
	builds := storedBuilds(db, template.RecipeHash)
	require.Len(t, builds, 1)
	assert.Equal(t, models.TemplateBuildBuilding, builds[0].Status)
}

// The sweep's queries on the production database: the unneeded build and the
// removed backend's go, the needed one stays.
func TestTemplateBuildSweep_Postgres(t *testing.T) {
	db := postgresSchema(t)
	require.NoError(t, db.AutoMigrate(&models.MachineTemplate{}, &models.ScenarioInstanceType{}, &models.TemplateBuild{}, &configModels.Feature{}))
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, false)
	template := models.MachineTemplate{Name: "web", InstanceType: "s", SetupScript: "apt-get install -y nginx", Prebuild: true,
		CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "debian-12"}}}
	require.NoError(t, db.Create(&template).Error)
	require.NoError(t, db.First(&template, "id = ?", template.ID).Error)
	for _, build := range []struct{ hash, backend string }{{template.RecipeHash, "b1"}, {"0123456789abcdef", "b1"}, {template.RecipeHash, "gone"}} {
		require.NoError(t, models.RecordTemplateBuild(db, build.hash, build.backend, models.TemplateBuildReady, ""))
	}

	services.NewTemplateBuildService(db).SweepBuilds()

	var left []models.TemplateBuild
	require.NoError(t, db.Find(&left).Error)
	require.Len(t, left, 1)
	assert.Equal(t, template.RecipeHash+"/b1", left[0].Hash+"/"+left[0].Backend)
	assert.Equal(t, []string{"b1/0123456789abcdef"}, fake.deleted)
}

// A build moves on without anyone opening the template: the refresh reads the
// builds still running, and asks for none.
func TestTemplateBuildRefresh_RunningBuilds_TheirStateIsRead(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := prebuiltTemplateWithoutBuilds(t, db)
	other := prebuiltTemplateWithoutBuilds(t, db)
	require.NoError(t, db.Model(&other).Update("setup_script", "apt-get install -y apache2").Error)
	require.NoError(t, models.RefreshRecipeHash(db, other.ID))
	other = reloadTemplate(t, db, other.ID)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildBuilding, ""))
	require.NoError(t, models.RecordTemplateBuild(db, other.RecipeHash, "b1", models.TemplateBuildBuilding, ""))
	fake.status["b1/"+template.RecipeHash] = ttServices.TemplateBuildStatus{Hash: template.RecipeHash, Status: "ready", Message: "Template is ready"}
	fake.status["b1/"+other.RecipeHash] = ttServices.TemplateBuildStatus{Hash: other.RecipeHash, Status: "error", Message: "Setup script failed", ErrorDetail: "exit status 100"}

	services.NewTemplateBuildService(db).RefreshRunningBuilds()

	assert.Equal(t, models.TemplateBuildReady, storedBuilds(db, template.RecipeHash)[0].Status)
	assert.Equal(t, models.TemplateBuildError, storedBuilds(db, other.RecipeHash)[0].Status)
	assert.Empty(t, fake.requested(), "a fresh failure waits for its retry")
}

// A backend upgraded to one that builds templates gets asked again.
func TestTemplateBuildSweep_UnsupportedBuild_RetriedAfterAnHour(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := prebuiltTemplateWithoutBuilds(t, db)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildUnsupported, ""))
	require.NoError(t, db.Model(&models.TemplateBuild{}).Where("hash = ?", template.RecipeHash).
		UpdateColumn("updated_at", time.Now().Add(-2*time.Hour)).Error)

	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Len(t, fake.requested(), 1)
}

// A setup script that fails three builds in a row fails the next ones too:
// the sweep then asks once a day, not every hour.
func TestTemplateBuildSweep_ScriptFailedThreeTimes_RetriedDaily(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	switchMachineTemplates(t, db, true)
	template := prebuiltTemplateWithoutBuilds(t, db)
	fake.status["b1/"+template.RecipeHash] = ttServices.TemplateBuildStatus{Hash: template.RecipeHash, Status: "error", Message: "Setup script failed", ErrorDetail: "exit status 100"}
	sweep := services.NewTemplateBuildService(db)
	for range 3 {
		require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildBuilding, ""))
		sweep.RefreshRunningBuilds() // reads the failure
	}
	ageBy := func(d time.Duration) {
		require.NoError(t, db.Model(&models.TemplateBuild{}).Where("hash = ?", template.RecipeHash).
			UpdateColumn("updated_at", time.Now().Add(-d)).Error)
	}

	ageBy(2 * time.Hour)
	sweep.SweepBuilds()
	assert.Empty(t, fake.requested(), "an hour is not enough after three script failures")

	ageBy(25 * time.Hour)
	sweep.SweepBuilds()
	assert.Len(t, fake.requested(), 1)
}
