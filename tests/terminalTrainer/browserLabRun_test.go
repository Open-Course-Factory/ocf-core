package terminalTrainer_tests

import (
	"testing"

	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// browserLabRunInput is a lab of a main machine and a router on one switch,
// the router also on the internet switch.
func browserLabRunInput() dto.LabRunInput {
	return dto.LabRunInput{
		Switches: []dto.LabRunSwitch{{Name: "lan", Kind: "lab"}, {Name: "wan", Kind: "internet"}},
		Machines: []dto.LabRunMachine{
			{Name: "pc", Session: dto.CreateComposedSessionInput{Name: "lab · pc", Size: "s"},
				NICs: []dto.LabRunNIC{{Port: "eth1", Switch: "lan", Vlan: 10}}},
			{Name: "router", Session: dto.CreateComposedSessionInput{Name: "lab · router", Size: "s"},
				NICs: []dto.LabRunNIC{{Port: "eth1", Switch: "lan"}, {Port: "eth0", Switch: "wan"}}},
		},
	}
}

// A lab run in the browser is one row per machine, linked as a lab run, its
// ports all plugged in; no server is asked anything.
func TestStartLocalLabRun_KeepsOneRowPerMachineAndAsksTTBackendNothing(t *testing.T) {
	svc, rec, userID, plan, db := localSessionFixtureWithDB(t)

	started, err := svc.StartLocalLabRun(userID, browserLabRunInput(), plan)

	require.NoError(t, err)
	assert.Empty(t, sessionCalls(rec))
	var rows []models.Terminal
	require.NoError(t, db.Where("user_id = ?", userID).Order("lab_machine").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, "pc", rows[0].LabMachine)
	assert.Equal(t, "router", rows[1].LabMachine)
	for _, row := range rows {
		assert.True(t, models.IsLocalSessionID(row.SessionID), row.SessionID)
		assert.Equal(t, models.StateRunning, row.State)
		assert.NotEmpty(t, row.LabRunID)
		assert.Equal(t, rows[0].LabRunID, row.LabRunID)
		assert.False(t, row.CountsTowardQuota())
	}
	assert.Equal(t, rows[0].SessionID, started.SessionID, "the answer is the main machine's")
	assert.Equal(t, []models.LabPort{{Port: "eth1", Switch: "lan", Vlan: 10, Connected: true}}, rows[0].LabPorts)
	assert.Len(t, rows[1].LabPorts, 2)
}
