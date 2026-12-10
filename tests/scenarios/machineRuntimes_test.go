package scenarios_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

func TestMachineRuntimes_EachRuntimeRunsScriptsInItsOwnMachines(t *testing.T) {
	server, browser := &mockVerificationService{}, &mockVerificationService{}
	runtimes := services.NewMachineRuntimes(nil, nil, nil, services.NewRunMachines(server, browser))

	local := runtimes.For(terminalServices.BrowserRuntime)
	_, _, _, err := local.ExecInContainer("local-1", []string{"true"}, nil, 5)
	require.NoError(t, err)

	assert.Equal(t, terminalServices.BrowserRuntime, local.Name())
	assert.True(t, local.Capabilities(false).NeedsDeviceFit, "the browser runtime declares the browser host's capabilities")
	assert.Len(t, browser.execCalls, 1)
	assert.Empty(t, server.execCalls)
	assert.Equal(t, terminalServices.ServerRuntime, runtimes.For(terminalServices.ServerRuntime).Name())
}
