package scenarios_test

// Deleting a lab never deletes a template: the lab's own one stays, unused,
// for its managers to keep, promote or delete.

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

func deleteLab(t *testing.T, db *gorm.DB, lab *models.Scenario) {
	t.Helper()
	require.NoError(t, db.Delete(&models.Scenario{}, "id = ?", lab.ID).Error)
	_, err := services.CleanUpDeletedScenario(db, lab.ID)
	require.NoError(t, err)
}

func templateLive(t *testing.T, db *gorm.DB, id uuid.UUID) bool {
	t.Helper()
	var live int64
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", id).Count(&live).Error)
	return live == 1
}

func TestLabDelete_OwnTemplate_KeptUnused(t *testing.T) {
	db := freshTestDB(t)
	lab := makeScenario(t, db, "lab", "author", nil, false)
	assert.True(t, reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).LabOwned, "a lab's own template is lab-owned")

	deleteLab(t, db, lab)
	assert.True(t, templateLive(t, db, lab.MainMachine().MachineTemplateID))
}

func TestLabDelete_PublicTemplate_Kept(t *testing.T) {
	db := freshTestDB(t)
	public := makeTemplate(t, db, "platform-debian", nil, true)
	labA := makeScenario(t, db, "lab-a", "a", nil, false)
	labB := makeScenario(t, db, "lab-b", "b", nil, false)
	pointLabAt(t, db, labA, public.ID)
	pointLabAt(t, db, labB, public.ID)

	deleteLab(t, db, labB)
	assert.True(t, templateLive(t, db, public.ID))
	var survivor models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate").First(&survivor, "id = ?", labA.ID).Error)
	assert.NotNil(t, survivor.MainTemplate(), "the other lab keeps its machine")
}

func TestLabDelete_OrganizationTemplate_Kept(t *testing.T) {
	db := freshTestDB(t)
	orgID := uuid.New()
	shared := makeTemplate(t, db, "org-router", &orgID, false)
	lab := makeScenario(t, db, "lab", "a", &orgID, false)
	pointLabAt(t, db, lab, shared.ID)

	deleteLab(t, db, lab)
	assert.True(t, templateLive(t, db, shared.ID), "a template made on its own outlives the labs using it")
}

func TestLabDelete_OwnTemplateAnotherLabRunsOn_KeptAfterTheLastLab(t *testing.T) {
	db := freshTestDB(t)
	labA := makeScenario(t, db, "lab-a", "a", nil, false)
	labB := makeScenario(t, db, "lab-b", "b", nil, false)
	pointLabAt(t, db, labB, labA.MainMachine().MachineTemplateID)

	deleteLab(t, db, labA)
	assert.True(t, templateLive(t, db, labA.MainMachine().MachineTemplateID), "lab B still runs on it")
	deleteLab(t, db, labB)
	assert.True(t, templateLive(t, db, labA.MainMachine().MachineTemplateID))
}

// A frozen copy is kept too: past runs of its labs ran on it.
func TestLabDelete_LastLabOnAFrozenCopy_CopyKept(t *testing.T) {
	db := freshTestDB(t)
	template := makeTemplate(t, db, "router", nil, false)
	labA := makeScenario(t, db, "lab-a", "a", nil, false)
	labB := makeScenario(t, db, "lab-b", "b", nil, false)
	pointLabAt(t, db, labA, template.ID)
	pointLabAt(t, db, labB, template.ID)
	require.NoError(t, models.FreezeForItsLabs(db, &template, time.Now()))
	frozenID := labTemplateID(t, db, labA.ID)

	deleteLab(t, db, labA)
	assert.True(t, templateLive(t, db, frozenID), "lab B still runs on it")
	deleteLab(t, db, labB)
	assert.True(t, templateLive(t, db, frozenID))
	assert.True(t, templateLive(t, db, template.ID), "the live template was made on its own")
}
