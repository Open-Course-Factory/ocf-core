package terminalTrainer_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

func TestByRuntime_For_AnswersTheRunsStoredRuntime(t *testing.T) {
	hosts := terminalServices.ByRuntime[string]{Server: "server", Browser: "browser"}

	assert.Equal(t, "browser", hosts.For(terminalServices.BrowserRuntime))
	assert.Equal(t, "server", hosts.For(terminalServices.ServerRuntime))
	assert.Equal(t, "server", hosts.For(""), "a run stored before the runtime was recorded runs on the server")
}

func TestByRuntime_ForSession_ReadsTheSessionIDFormat(t *testing.T) {
	hosts := terminalServices.ByRuntime[string]{Server: "server", Browser: "browser"}

	assert.Equal(t, "browser", hosts.ForSession("local-0b9f"))
	assert.Equal(t, "server", hosts.ForSession("4f1c-incus-session"))
}

func TestMachineHosts_Capabilities_DeclareTodaysDifferences(t *testing.T) {
	hosts := terminalServices.NewMachineHosts(nil)

	server := hosts.For(terminalServices.ServerRuntime)
	assert.Equal(t, terminalServices.ServerRuntime, server.Name())
	lone := server.Capabilities(false)
	assert.Equal(t, terminalServices.LabMachinesCeiling, lone.MaxMachines)
	assert.Equal(t, 8, lone.MaxSwitches)
	assert.Equal(t, 8, lone.MaxPortsPerMachine)
	assert.True(t, lone.Persistence, "a lone machine on a server may be kept across a stop")
	assert.False(t, server.Capabilities(true).Persistence, "a lab run's machines are ephemeral")
	assert.True(t, lone.VMs && lone.Supervision && lone.TemplateBuilds && lone.BuildFeatures && lone.ServerBudget)
	assert.False(t, lone.NeedsDeviceFit || lone.PacketCapture)
	assert.Equal(t, models.ConsoleProxied, lone.Console)

	browser := hosts.For(terminalServices.BrowserRuntime)
	assert.Equal(t, terminalServices.BrowserRuntime, browser.Name())
	assert.Equal(t, terminalServices.Capabilities{MaxMachines: 1, MaxPortsPerMachine: 1, Internet: true, InternetRelay: true,
		OneLiveRunPerLearner: true, NeedsDeviceFit: true, Console: models.ConsoleInPage}, browser.Capabilities(false))
}

func TestRuntimeCapabilities_ReadsReproduceTodaysRuntimeChecks(t *testing.T) {
	server := models.SessionCapabilities("4f1c-incus-session")
	assert.True(t, server.ServerRecord && server.StartsAhead && server.HostnameAtCreate && server.RunsLabRuns())
	assert.False(t, server.InternetRelay || server.OneLiveRunPerLearner)

	browser := models.SessionCapabilities(models.LocalSessionIDPrefix + "1")
	assert.False(t, browser.ServerRecord || browser.StartsAhead || browser.HostnameAtCreate || browser.RunsLabRuns())
	assert.True(t, browser.Holds(1, 0), "a browser run holds one machine")
	assert.False(t, browser.Holds(2, 0), "a browser run holds no second machine")
	assert.False(t, browser.Holds(1, 1), "a browser run holds no switch")

	lab := models.TerminalCapabilities(&models.Terminal{SessionID: "m1", LabRunID: "run"})
	assert.False(t, lab.Persistence, "a machine of a lab run is ephemeral")
}

// A terminal's wire form says what its runtime can do, so a list of sessions
// shows the history, supervision and pause buttons by capability.
func TestTerminalOutput_DescribesItsRuntime(t *testing.T) {
	local := dto.TerminalModelToTerminalOutput(&models.Terminal{SessionID: models.LocalSessionIDPrefix + "1"})
	assert.Equal(t, models.RuntimeBrowser, local.Runtime)
	assert.Equal(t, dto.RuntimeCapabilities{NeedsDeviceFit: true}, local.Capabilities)

	labMachine := dto.TerminalModelToTerminalOutput(&models.Terminal{SessionID: "m1", LabRunID: "run"})
	assert.Equal(t, models.RuntimeServer, labMachine.Runtime)
	assert.Equal(t, dto.RuntimeCapabilities{Supervision: true, CommandHistory: true, ExposedPorts: true, Rewiring: true},
		labMachine.Capabilities, "a machine of a lab run cannot be paused")
}
