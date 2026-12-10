package terminalTrainer_tests

import (
	"fmt"
	"testing"

	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/terminalTrainer/services"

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

// Core keeps a browser lab run's cables: a cut is recorded, read back as the
// run's port states, and handed to the page's observer; a port the run does
// not have is refused.
func TestBrowserLabRun_SetPort_IsRecordedAndToldToThePage(t *testing.T) {
	svc, _, userID, plan, _ := localSessionFixtureWithDB(t)
	started, err := svc.StartLocalLabRun(userID, browserLabRunInput(), plan)
	require.NoError(t, err)
	var told []string
	services.SetLabPortObserver(func(runSessionID, machine, port string, connected bool) {
		told = append(told, fmt.Sprintf("%s %s/%s %v", runSessionID, machine, port, connected))
	})
	t.Cleanup(func() { services.SetLabPortObserver(nil) })

	require.NoError(t, svc.SetLabPort(started.SessionID, "router", "eth1", false))

	state, err := svc.LabState(started.SessionID)
	require.NoError(t, err)
	require.NotNil(t, state.RewiringSupported)
	assert.True(t, *state.RewiringSupported)
	assert.ElementsMatch(t, []dto.LabPortState{
		{Machine: "pc", Port: "eth1", Connected: true},
		{Machine: "router", Port: "eth1", Connected: false},
		{Machine: "router", Port: "eth0", Connected: true},
	}, state.Ports)
	assert.Equal(t, []string{started.SessionID + " router/eth1 false"}, told)

	assert.ErrorIs(t, svc.SetLabPort(started.SessionID, "router", "eth7", false), services.ErrNoSuchLabPort)
}

// One run in the browser at a time, whatever its number of machines; and the
// run lives or ends as a whole, with no server asked anything.
func TestBrowserLabRun_IsTheLearnersOneRunAndEndsAsAWhole(t *testing.T) {
	svc, rec, userID, plan, db := localSessionFixtureWithDB(t)
	started, err := svc.StartLocalLabRun(userID, browserLabRunInput(), plan)
	require.NoError(t, err)

	_, err = svc.StartLocalLabRun(userID, browserLabRunInput(), plan)
	assert.ErrorIs(t, err, services.ErrLocalMachineBusy)
	_, err = svc.StartLocalSession(userID, dto.CreateComposedSessionInput{Size: "s"}, plan)
	assert.ErrorIs(t, err, services.ErrLocalMachineBusy)

	var router models.Terminal
	require.NoError(t, db.First(&router, "user_id = ? AND lab_machine = ?", userID, "router").Error)
	require.NoError(t, svc.StopSession(router.SessionID))

	var live int64
	require.NoError(t, db.Model(&models.Terminal{}).Where("user_id = ? AND state <> ?", userID, models.StateDeleted).Count(&live).Error)
	assert.Zero(t, live, "stopping one machine ends the run")
	assert.Empty(t, sessionCalls(rec))
	_, err = svc.StartLocalSession(userID, dto.CreateComposedSessionInput{Size: "s"}, plan)
	assert.NoError(t, err, "the learner may start another once it has ended")
	assert.NotEmpty(t, started.SessionID)
}
