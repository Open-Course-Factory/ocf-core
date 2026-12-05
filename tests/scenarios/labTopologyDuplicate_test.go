package scenarios_test

// A lab's copy has the same network: its machines, switches and cables.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func TestDuplicateScenario_CopiesTheLabNetwork(t *testing.T) {
	db := freshTestDB(t)
	source := makeScenario(t, db, "network-source", "creator-1", nil, false)
	shared := makeTemplate(t, db, "client-template", nil, true)
	client := models.ScenarioMachine{ScenarioID: source.ID, Name: "client", Order: 1, MachineTemplateID: shared.ID, X: 10, Y: 20}
	require.NoError(t, db.Create(&client).Error)
	lan := models.ScenarioSwitch{ScenarioID: source.ID, Name: "lan", Kind: models.SwitchKindLab, X: 5}
	require.NoError(t, db.Create(&lan).Error)
	require.NoError(t, db.Create(&models.ScenarioCable{ScenarioID: source.ID, MachineID: client.ID, Port: "eth0",
		SwitchID: lan.ID, TaggedVlans: []int{10, 20}}).Error)

	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(source.ID, "duplicating-user", nil)
	require.NoError(t, err)

	var machines []models.ScenarioMachine
	require.NoError(t, db.Where("scenario_id = ?", copied.ID).Order(`"order"`).Find(&machines).Error)
	require.Len(t, machines, 2)
	assert.Equal(t, source.MainMachine().Name, machines[0].Name)
	assert.NotEqual(t, source.MainMachine().MachineTemplateID, machines[0].MachineTemplateID, "the main machine gets a template of its own")
	assert.Equal(t, "client", machines[1].Name)
	assert.Equal(t, shared.ID, machines[1].MachineTemplateID, "another machine runs on the same template")
	assert.Equal(t, 10.0, machines[1].X)

	var switches []models.ScenarioSwitch
	require.NoError(t, db.Where("scenario_id = ?", copied.ID).Find(&switches).Error)
	require.Len(t, switches, 1)
	assert.Equal(t, "lan", switches[0].Name)
	assert.NotEqual(t, lan.ID, switches[0].ID)

	var cables []models.ScenarioCable
	require.NoError(t, db.Where("scenario_id = ?", copied.ID).Find(&cables).Error)
	require.Len(t, cables, 1)
	assert.Equal(t, machines[1].ID, cables[0].MachineID, "the cable plugs the copy's machine")
	assert.Equal(t, switches[0].ID, cables[0].SwitchID, "into the copy's switch")
	assert.Equal(t, []int{10, 20}, cables[0].TaggedVlans)
}
