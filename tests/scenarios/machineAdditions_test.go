package scenarios_test

// What a lab adds to one of its machines: a setup script of its own, run after
// the machine template's, on a machine that started from its template's build
// too.

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// addToMachine gives the lab's machine of that order a setup script of its own.
func addToMachine(t *testing.T, f labRunFixture, order int, script string) {
	t.Helper()
	require.NoError(t, f.db.Model(&models.ScenarioMachine{}).Where(map[string]any{"scenario_id": f.lab.ID, "order": order}).
		Update("setup_script", script).Error)
}

// setupsOf are the machine's setup scripts as they ran, in order.
func (m *layeredMachines) setupsOf(sessionID string, names ...string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ran := []string{}
	for _, script := range m.scripts[sessionID] {
		for _, name := range names {
			if strings.Contains(script, name) {
				ran = append(ran, name)
			}
		}
	}
	return ran
}

func TestMachineAddition_PlainMachine_RunsAfterItsTemplatesScript(t *testing.T) {
	f, _, _ := newPrebuiltBrowserLab(t)
	addToMachine(t, f, 1, "echo router-addition")
	main, router := offeredRun(t, f, "")
	machines := &layeredMachines{}

	buildRunOn(t, f, machines, main)

	assert.Equal(t, []string{"router-setup", "router-addition"}, machines.setupsOf(router, "router-setup", "router-addition"))
	assert.Equal(t, terminalModels.BuildStateReady, terminalRow(t, f.db, router).BuildState)
	assert.Empty(t, machines.setupsOf(main, "router-addition"), "on its machine only")
}

func TestMachineAddition_MachineStartedFromItsBuild_RunsAlone(t *testing.T) {
	f, _, hash := newPrebuiltBrowserLab(t)
	addToMachine(t, f, 1, "echo router-addition")
	main, router := offeredRun(t, f, hash)
	machines := &layeredMachines{booted: map[string]string{router: hash}}
	var while string
	machines.onScript = func(script string) {
		if strings.Contains(script, "router-addition") {
			while = terminalRow(t, f.db, router).BuildState
		}
	}

	buildRunOn(t, f, machines, main)

	assert.Equal(t, []string{"router-addition"}, machines.setupsOf(router, "router-setup", "router-addition"))
	assert.Equal(t, terminalModels.BuildStateSetup, while, "the learner sees it being set up")
	assert.Equal(t, terminalModels.BuildStateCopied, terminalRow(t, f.db, router).BuildState)
}

// On a server, the main machine copied from its build and nothing else to run:
// the addition still takes the build off the request and runs.
func TestMachineAddition_MainMachineCopiedOnAServer_Runs(t *testing.T) {
	f := newLabRunFixture(t, true)
	prebuildLabMachines(t, f, "main")
	addToMachine(t, f, 0, "#!/usr/bin/env python3\nprint('main-addition')")

	require.Equal(t, 200, f.launch(t).Code)

	main := f.labTerminals(t)[f.lab.MainMachine().Name]
	scripts := strings.Join(f.tt.scriptsOn(main.SessionID), "\n")
	assert.NotContains(t, scripts, "main-setup")
	assert.Contains(t, scripts, "main-addition")
	assert.Equal(t, terminalModels.BuildStateCopied, main.BuildState)
}

func TestMachineAddition_Fails_TheRunSaysSo(t *testing.T) {
	f := newLabRunFixture(t, true)
	addToMachine(t, f, 1, "echo router-addition")
	f.tt.failScript = "router-addition"

	run := f.launchedRun(t)

	assert.Equal(t, "setup_failed", run.Status)
	assert.Equal(t, "failed", buildStates(f.preparation(t, run))["router"])
}

// The page waits for a build as long as its scripts may take: what the lab
// adds to a machine is one more.
func TestMachineAddition_TheLaunchsTimeoutCountsIt(t *testing.T) {
	f := newLabRunFixture(t, true)
	run := f.launchedRun(t)
	run.Status = "provisioning"
	timeout := func() int {
		return services.NewScenarioSessionService(f.db, &mockFlagService{}, &mockVerificationService{}).CurrentStepProvisioningTimeout(&run)
	}
	plain := timeout()

	addToMachine(t, f, 0, "echo main-addition")
	withMain := timeout()
	addToMachine(t, f, 1, "echo router-addition")

	assert.Greater(t, withMain, plain)
	assert.Equal(t, withMain-plain, timeout()-withMain, "as much for another machine's")
}
