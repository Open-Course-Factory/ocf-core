package terminalTrainer_tests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	assert.Equal(t, terminalServices.Capabilities{MaxMachines: 4, MaxSwitches: 8, MaxPortsPerMachine: 4, Rewiring: true, VLANs: true,
		PacketCapture: true, Internet: true, InternetRelay: true, OneLiveRunPerLearner: true, NeedsDeviceFit: true, LearnerOwnsMachine: true, ImageLayers: true, ConfirmsBuilds: true,
		Images:  []models.RuntimeImage{{Name: "debian", OsType: "deb"}},
		Console: models.ConsoleInPage, DesktopConsole: models.ConsoleInPageDesktop, MaxDesktopsPerRun: 1}, browser.Capabilities(false))
}

func TestRuntimeCapabilities_ReadsReproduceTodaysRuntimeChecks(t *testing.T) {
	server := models.SessionCapabilities("4f1c-incus-session")
	assert.True(t, server.ServerRecord && server.StartsAhead && server.HostnameAtCreate && server.RunsLabRuns())
	assert.False(t, server.InternetRelay || server.OneLiveRunPerLearner)

	browser := models.SessionCapabilities(models.LocalSessionIDPrefix + "1")
	assert.False(t, browser.ServerRecord || browser.StartsAhead || browser.HostnameAtCreate)
	assert.True(t, browser.RunsLabRuns())
	assert.True(t, browser.Holds(4, 8, 4), "a browser run holds four machines on eight switches")
	assert.False(t, browser.Holds(5, 0, 0), "a browser run holds no fifth machine")
	assert.False(t, browser.Holds(1, 0, 5), "a browser machine takes no fifth cable")

	lab := models.TerminalCapabilities(&models.Terminal{SessionID: "m1", LabRunID: "run"})
	assert.False(t, lab.Persistence, "a machine of a lab run is ephemeral")
}

// A terminal's wire form says what its runtime can do, so a list of sessions
// shows the history, supervision and pause buttons by capability.
func TestTerminalOutput_DescribesItsRuntime(t *testing.T) {
	local := dto.TerminalModelToTerminalOutput(&models.Terminal{SessionID: models.LocalSessionIDPrefix + "1"})
	assert.Equal(t, models.RuntimeBrowser, local.Runtime)
	assert.Equal(t, dto.RuntimeCapabilities{Rewiring: true, PacketCapture: true, NeedsDeviceFit: true}, local.Capabilities)

	labMachine := dto.TerminalModelToTerminalOutput(&models.Terminal{SessionID: "m1", LabRunID: "run"})
	assert.Equal(t, models.RuntimeServer, labMachine.Runtime)
	assert.Equal(t, dto.RuntimeCapabilities{Supervision: true, CommandHistory: true, ExposedPorts: true, Rewiring: true},
		labMachine.Capabilities, "a machine of a lab run cannot be paused")
}

// The disk quota sums only runtimes that have extra disks: a browser row is
// left out even should it name some.
func TestExtraDiskUsage_LeavesOutRuntimesWithoutExtraDisks(t *testing.T) {
	db := freshTestDB(t)
	for _, sessionID := range []string{"server-session", models.LocalSessionIDPrefix + "1"} {
		require.NoError(t, db.Create(&models.Terminal{SessionID: sessionID, UserID: "learner", State: models.StateRunning,
			ExpiresAt: time.Now().Add(time.Hour), ExtraDiskGB: 3}).Error)
	}

	_, used, err := models.ExtraDiskUsage(db, "learner", nil)

	require.NoError(t, err)
	assert.Equal(t, 3, used)
}
