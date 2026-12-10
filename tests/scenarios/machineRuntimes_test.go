package scenarios_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	ttDto "soli/formations/src/terminalTrainer/dto"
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

// termsDownStarter is a terminal service whose terms cannot be read: nothing
// else of it may be asked.
type termsDownStarter struct{ started bool }

func (s *termsDownStarter) GetTerms() (string, error) {
	return "", errors.New("tt-backend unreachable")
}
func (s *termsDownStarter) StartComposedSession(string, ttDto.CreateComposedSessionInput, any) (*ttDto.TerminalSessionResponse, error) {
	s.started = true
	return nil, nil
}
func (s *termsDownStarter) StartLabRun(string, ttDto.LabRunInput, *paymentModels.SubscriptionPlan) (*ttDto.TerminalSessionResponse, error) {
	s.started = true
	return nil, nil
}
func (s *termsDownStarter) StartLocalSession(string, ttDto.CreateComposedSessionInput, *paymentModels.SubscriptionPlan) (*ttDto.TerminalSessionResponse, error) {
	s.started = true
	return nil, nil
}

func TestServerRuntime_StartRun_TermsDown_RefusesBeforeAnyMachine(t *testing.T) {
	starter := &termsDownStarter{}
	runtimes := services.NewMachineRuntimes(nil, starter, nil, services.NewRunMachines(&mockVerificationService{}, &mockVerificationService{}))

	_, err := runtimes.For(terminalServices.ServerRuntime).StartRun(services.RunSpec{UserID: "learner", Lab: &models.Scenario{}})

	notPrepared, ok := errors.AsType[*services.RunNotPrepared](err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, services.RunStageTerms, notPrepared.Stage)
	assert.False(t, starter.started)
}

func TestBrowserRuntime_Provision_BuildsTheMainMachineInTheBrowser(t *testing.T) {
	lab := models.Scenario{Machines: []models.ScenarioMachine{{Order: models.MainMachineOrder, MachineTemplate: &models.MachineTemplate{InstanceType: "s"}}}}
	runtimes := services.NewMachineRuntimes(nil, nil, nil, services.NewRunMachines(&mockVerificationService{}, &mockVerificationService{}))

	provisioning, err := runtimes.For(terminalServices.BrowserRuntime).Provision(lab, nil, nil, "")

	require.NoError(t, err)
	assert.Equal(t, terminalServices.BrowserRuntime, provisioning.Runtime())
	assert.True(t, provisioning.Capabilities().NeedsDeviceFit)
	assert.False(t, provisioning.Capabilities().ServerBudget, "a browser run reserves no server budget")
}
