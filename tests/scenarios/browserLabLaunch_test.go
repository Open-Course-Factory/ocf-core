package scenarios_test

import (
	"net/http"
	"testing"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newBrowserLabFixture is the lab run fixture set to run in the learner's
// browser, on a plan that allows it, with nothing to run in its machines at
// launch: no tab is connected to run it.
func newBrowserLabFixture(t *testing.T) labRunFixture {
	t.Helper()
	f := newLabRunFixture(t, true)
	switchLocalMachines(t, f.db, true)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("local_machines", paymentModels.LocalMachinesAllowed).Error)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineLocal).Error)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("1 = 1").
		Updates(map[string]any{"setup_script": "", "shell_prompt": ""}).Error)
	require.NoError(t, f.db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", f.lab.ID).Update("background_script", "").Error)
	return f
}

// A lab the browser holds launches there: a terminal per machine in the tab,
// linked as one lab run, and no server asked for anything.
func TestLaunchLab_InTheBrowser_OneLabRunInTheTab(t *testing.T) {
	f := newBrowserLabFixture(t)

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	terminals := f.labTerminals(t)
	require.Len(t, terminals, 2)
	main, router := terminals[f.lab.MainMachine().Name], terminals["router"]
	assert.True(t, terminalModels.IsLocalSessionID(main.SessionID), main.SessionID)
	assert.True(t, terminalModels.IsLocalSessionID(router.SessionID), router.SessionID)
	assert.Equal(t, main.LabRunID, router.LabRunID)
	assert.Empty(t, f.tt.labBodies, "no server builds a browser run")
	assert.Zero(t, f.tt.sessionCalls)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	assert.Equal(t, models.ScenarioMachineLocal, run.Machine)
	assert.Equal(t, main.SessionID, *run.TerminalSessionID)
}
