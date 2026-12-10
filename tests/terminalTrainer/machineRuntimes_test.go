package terminalTrainer_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"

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
	assert.Equal(t, terminalServices.ConsoleProxied, server.Console())

	browser := hosts.For(terminalServices.BrowserRuntime)
	assert.Equal(t, terminalServices.BrowserRuntime, browser.Name())
	assert.Equal(t, terminalServices.Capabilities{MaxMachines: 1, MaxPortsPerMachine: 1, Internet: true, NeedsDeviceFit: true},
		browser.Capabilities(false))
	assert.Equal(t, terminalServices.ConsoleInPage, browser.Console())
}
