package scenarios_test

// Re-importing or re-seeding a lab whose template is shared, public or frozen
// gives the lab a new template of its own and leaves the shared one alone:
// the re-import is about this lab, not about every lab on its machine.

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func seedProbeLab(t *testing.T, db *gorm.DB) (*services.ScenarioSeedService, dto.SeedScenarioInput, *models.Scenario, string) {
	t.Helper()
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	seeder := services.NewScenarioSeedService(db)
	input := dto.SeedScenarioInput{Title: "Probe Lab", OsType: "deb", SetupScript: "echo v1",
		CompatibleInstanceTypes: []string{"debian-12"}, Steps: []dto.SeedStepInput{{Title: "Level 0"}}}
	lab, _, err := seeder.SeedScenario(input, teacher, nil, &orgID)
	require.NoError(t, err)
	return seeder, input, lab, teacher
}

func TestReseed_LabOnAPublicTemplate_GetsItsOwnTemplate(t *testing.T) {
	db := freshTestDB(t)
	seeder, input, lab, teacher := seedProbeLab(t, db)
	public := makeTemplate(t, db, "platform-debian", nil, true)
	require.NoError(t, db.Create(&models.ScenarioInstanceType{MachineTemplateID: &public.ID, InstanceType: "alpine-3"}).Error)
	pointLabAt(t, db, lab, public.ID)

	input.SetupScript = "echo v2"
	input.CompatibleInstanceTypes = []string{"ubuntu-24"}
	_, isUpdate, err := seeder.SeedScenario(input, teacher, nil, lab.OrganizationID)
	require.NoError(t, err)
	require.True(t, isUpdate)

	assert.Equal(t, "echo platform-debian", reloadTemplate(t, db, public.ID).SetupScript, "the public template is untouched")
	assert.Equal(t, []string{"alpine-3"}, templateImages(t, db, public.ID))
	ownID := labTemplateID(t, db, lab.ID)
	assert.NotEqual(t, public.ID, ownID)
	own := reloadTemplate(t, db, ownID)
	assert.Equal(t, "echo v2", own.SetupScript)
	assert.True(t, own.LabOwned)
	assert.Equal(t, []string{"ubuntu-24"}, templateImages(t, db, ownID))
}

func TestReseed_AfterAFreeze_FrozenVersionUntouched(t *testing.T) {
	db := freshTestDB(t)
	seeder, input, lab, teacher := seedProbeLab(t, db)
	original := lab.MainMachine().MachineTemplateID
	other := makeScenario(t, db, "other-lab", teacher, lab.OrganizationID, false)
	pointLabAt(t, db, other, original)
	var template models.MachineTemplate
	require.NoError(t, db.First(&template, "id = ?", original).Error)
	require.NoError(t, freezeErr(models.FreezeForItsLabs(db, &template, time.Now())))
	frozenID := labTemplateID(t, db, lab.ID)

	input.SetupScript = "echo v2"
	input.CompatibleInstanceTypes = []string{"ubuntu-24"}
	_, _, err := seeder.SeedScenario(input, teacher, nil, lab.OrganizationID)
	require.NoError(t, err)

	frozen := reloadTemplate(t, db, frozenID)
	assert.Equal(t, "echo v1", frozen.SetupScript)
	assert.Equal(t, []string{"debian-12"}, templateImages(t, db, frozenID))
	assert.Equal(t, frozenID, labTemplateID(t, db, other.ID), "the other lab keeps its version")
	assert.Equal(t, []string{"debian-12"}, templateImages(t, db, original), "the live template keeps its images")
	assert.NotEqual(t, frozenID, labTemplateID(t, db, lab.ID))
}

func TestReseed_LabOnItsOwnTemplate_UpdatedInPlace(t *testing.T) {
	db := freshTestDB(t)
	seeder, input, lab, teacher := seedProbeLab(t, db)

	input.SetupScript = "echo v2"
	input.CompatibleInstanceTypes = []string{"ubuntu-24"}
	_, _, err := seeder.SeedScenario(input, teacher, nil, lab.OrganizationID)
	require.NoError(t, err)

	assert.Equal(t, lab.MainMachine().MachineTemplateID, labTemplateID(t, db, lab.ID))
	assert.Equal(t, "echo v2", reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).SetupScript)
	assert.Equal(t, []string{"ubuntu-24"}, templateImages(t, db, lab.MainMachine().MachineTemplateID))
}

func TestReimport_LabOnAPublicTemplate_GetsItsOwnTemplate(t *testing.T) {
	db := freshTestDB(t)
	importer := services.NewScenarioImporterService(db)
	dir := t.TempDir()
	writeTestFile(t, dir, "index.json", `{"title": "Imported Lab", "details": {"steps": [{"title": "One", "text": "one.md"}]}, "backend": {"imageid": "s"}}`)
	writeTestFile(t, dir, "one.md", "Do it")
	writeTestFile(t, dir, "background.sh", "echo v1")
	lab, err := importer.ImportFromDirectory(dir, "author", nil, nil, "builtin")
	require.NoError(t, err)
	public := makeTemplate(t, db, "platform-debian", nil, true)
	pointLabAt(t, db, lab, public.ID)

	writeTestFile(t, dir, "index.json", `{"title": "Imported Lab", "details": {"steps": [{"title": "One", "text": "one.md"}]}, "backend": {"imageid": "m"}}`)
	_, err = importer.ImportFromDirectory(dir, "author", nil, nil, "builtin")
	require.NoError(t, err)

	assert.Equal(t, "s", reloadTemplate(t, db, public.ID).InstanceType, "the public template is untouched")
	ownID := labTemplateID(t, db, lab.ID)
	assert.NotEqual(t, public.ID, ownID)
	assert.Equal(t, "m", reloadTemplate(t, db, ownID).InstanceType)
}

// A copied image is added by the lab that gets it, or by none: never by the
// source's lab.
func TestCopiedImages_NameTheirOwnLabOrNone(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "lab", "author", nil, false)
	require.NoError(t, db.Create(&models.ScenarioInstanceType{ScenarioID: lab.ID, MachineTemplateID: &lab.MainMachine().MachineTemplateID, InstanceType: "debian-12"}).Error)

	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(lab.ID, "duplicator", nil, nil)
	require.NoError(t, err)
	var duplicateImages []models.ScenarioInstanceType
	require.NoError(t, db.Where("machine_template_id = ?", copied.MainMachine().MachineTemplateID).Find(&duplicateImages).Error)
	require.Len(t, duplicateImages, 1)
	assert.Equal(t, copied.ID, duplicateImages[0].ScenarioID)

	other := makeScenario(t, db, "other", "author", nil, false)
	pointLabAt(t, db, other, lab.MainMachine().MachineTemplateID)
	var template models.MachineTemplate
	require.NoError(t, db.First(&template, "id = ?", lab.MainMachine().MachineTemplateID).Error)
	require.NoError(t, freezeErr(models.FreezeForItsLabs(db, &template, time.Now())))
	var frozenImages []models.ScenarioInstanceType
	require.NoError(t, db.Where("machine_template_id = ?", labTemplateID(t, db, lab.ID)).Find(&frozenImages).Error)
	require.Len(t, frozenImages, 1)
	assert.Equal(t, uuid.Nil, frozenImages[0].ScenarioID)
}
