package scenarios_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	ttDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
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

func (s *termsDownStarter) StartLocalLabRun(string, ttDto.LabRunInput, *paymentModels.SubscriptionPlan) (*ttDto.TerminalSessionResponse, error) {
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

// The run page reads what the run's runtime can do from the run's info,
// never from the terminal id: a lab run on the servers is supervised and has
// a history, cannot be paused, and each machine's console goes through core.
func TestLabRun_SessionInfo_DescribesItsRuntime(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil)
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Runtime      string          `json:"runtime"`
		Capabilities map[string]bool `json:"capabilities"`
		Lab          struct {
			Machines []struct {
				TerminalSessionID string `json:"terminal_session_id"`
				Console           struct {
					Kind string `json:"kind"`
					URL  string `json:"url"`
				} `json:"console"`
			} `json:"machines"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	assert.Equal(t, "incus", info.Runtime)
	assert.Equal(t, map[string]bool{"supervision": true, "command_history": true, "exposed_ports": true, "rewiring": true,
		"packet_capture": false, "persistence": false, "needs_device_fit": false}, info.Capabilities)
	require.Len(t, info.Lab.Machines, 2)
	for _, machine := range info.Lab.Machines {
		assert.Equal(t, "proxied", machine.Console.Kind)
		assert.Equal(t, "/api/v1/terminals/"+machine.TerminalSessionID+"/console", machine.Console.URL)
	}
}

// Bug 2, through the launch: a Local lab whose machine is a virtual machine
// is refused, not started in the browser without it.
func TestLaunchScenario_RefusesALocalVirtualMachine(t *testing.T) {
	db, userID, scenario, rec := localLaunchFixture(t, true, paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal)
	require.NoError(t, db.Model(&models.MachineTemplate{}).
		Where("id IN (?)", db.Model(&models.ScenarioMachine{}).Select("machine_template_id").Where("scenario_id = ?", scenario.ID)).
		Update("instance_kind", models.InstanceKindVM).Error)

	w := launchScenarioForTest(t, setupPersistenceRouter(t, db, userID), scenario.ID)

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, "body=%s", w.Body.String())
	assert.Contains(t, w.Body.String(), "virtual machine")
	assert.Equal(t, 0, rec.calls)
	var terminals int64
	require.NoError(t, db.Model(&terminalModels.Terminal{}).Where("user_id = ?", userID).Count(&terminals).Error)
	assert.Zero(t, terminals)
}

// The front reads a browser run's runtime from its info: no supervision, no
// history, no pause, and a device that must have room for it; its console is
// in the page.
func TestLocalRun_SessionInfo_DescribesTheBrowserRuntime(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal)
	w := launchScenarioForTest(t, setupPersistenceRouter(t, db, userID), scenario.ID)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	launched := decodeLaunch(t, w.Body.Bytes())

	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+launched.ScenarioSessionID+"/info", nil)
	setupTestRouterWithUser(db, userID).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Runtime      string            `json:"runtime"`
		Capabilities map[string]bool   `json:"capabilities"`
		Console      map[string]string `json:"console"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	assert.Equal(t, "local", info.Runtime)
	assert.Equal(t, map[string]bool{"supervision": false, "command_history": false, "exposed_ports": false, "rewiring": true,
		"packet_capture": true, "persistence": false, "needs_device_fit": true}, info.Capabilities)
	assert.Equal(t, map[string]string{"kind": "in_page"}, info.Console)
}

// labRunRecorder is a terminal service that records the lab runs started in
// the browser.
type labRunRecorder struct {
	termsDownStarter
	localLabRuns []ttDto.LabRunInput
}

func (r *labRunRecorder) StartLocalLabRun(_ string, run ttDto.LabRunInput, _ *paymentModels.SubscriptionPlan) (*ttDto.TerminalSessionResponse, error) {
	r.localLabRuns = append(r.localLabRuns, run)
	return &ttDto.TerminalSessionResponse{SessionID: "local-main"}, nil
}

// The browser runtime starts a lab of several machines as one lab run in the
// tab: every machine provisioned for the browser, each with its cables.
func TestBrowserRuntime_StartRun_ALabStartsEveryMachineInTheTab(t *testing.T) {
	f := newLabRunFixture(t, true)
	var lab models.Scenario
	require.NoError(t, services.LabTopologyPreload(f.db).First(&lab, "id = ?", f.lab.ID).Error)
	recorder := &labRunRecorder{}
	runtimes := services.NewMachineRuntimes(f.db, recorder, services.NewScenarioProvisioningService(f.db, nil),
		services.NewRunMachines(&mockVerificationService{}, &mockVerificationService{}))
	browser := runtimes.For(terminalServices.BrowserRuntime)
	main, err := browser.Provision(lab, nil, nil, "")
	require.NoError(t, err)

	started, err := browser.StartRun(services.RunSpec{UserID: f.learner, Lab: &lab, Main: main,
		Plan: &paymentModels.SubscriptionPlan{NetworkAccessEnabled: true}})

	require.NoError(t, err)
	assert.Equal(t, "local-main", started.SessionID)
	require.Len(t, recorder.localLabRuns, 1)
	run := recorder.localLabRuns[0]
	require.Len(t, run.Machines, 2)
	assert.Equal(t, "router", run.Machines[1].Name)
	for _, machine := range run.Machines {
		assert.Equal(t, terminalModels.LocalBackend, machine.Session.Backend, machine.Name)
		assert.Equal(t, []ttDto.LabRunNIC{{Port: "eth0", Switch: "lan", Vlan: 10}}, machine.NICs, machine.Name)
	}
}

// A run that went to the browser and is rebuilt after its lab outgrew the
// browser is refused, not started with more than the page can hold.
func TestBrowserRuntime_StartRun_ALabBeyondTheBrowserIsRefused(t *testing.T) {
	f := newLabRunFixture(t, true)
	for order := 2; order <= terminalModels.BrowserCapabilities().MaxMachines; order++ {
		template := models.MachineTemplate{Name: fmt.Sprintf("extra%d", order), InstanceType: "S", OsType: "deb", IsPublic: true}
		require.NoError(t, f.db.Create(&template).Error)
		require.NoError(t, f.db.Create(&models.ScenarioMachine{ScenarioID: f.lab.ID, Name: template.Name, Order: order, MachineTemplateID: template.ID}).Error)
	}
	var lab models.Scenario
	require.NoError(t, services.LabTopologyPreload(f.db).First(&lab, "id = ?", f.lab.ID).Error)
	recorder := &labRunRecorder{}
	browser := services.NewMachineRuntimes(f.db, recorder, services.NewScenarioProvisioningService(f.db, nil),
		services.NewRunMachines(&mockVerificationService{}, &mockVerificationService{})).For(terminalServices.BrowserRuntime)
	main, err := browser.Provision(lab, nil, nil, "")
	require.NoError(t, err)

	_, err = browser.StartRun(services.RunSpec{UserID: f.learner, Lab: &lab, Main: main, Plan: &paymentModels.SubscriptionPlan{}})

	require.ErrorIs(t, err, services.ErrLabRunNeedsContainers)
	assert.Empty(t, recorder.localLabRuns)
}

// A run placed in the browser and rebuilt after one of its lab's machines
// moved to another distribution is refused, not started on Debian.
func TestBrowserRuntime_StartRun_AMachineOnAnotherDistributionIsRefused(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("name = ?", "router").Update("os_type", "apk").Error)
	var lab models.Scenario
	require.NoError(t, services.LabTopologyPreload(f.db).First(&lab, "id = ?", f.lab.ID).Error)
	recorder := &labRunRecorder{}
	browser := services.NewMachineRuntimes(f.db, recorder, services.NewScenarioProvisioningService(f.db, nil),
		services.NewRunMachines(&mockVerificationService{}, &mockVerificationService{})).For(terminalServices.BrowserRuntime)
	main, err := browser.Provision(lab, nil, nil, "")
	require.NoError(t, err)

	_, err = browser.StartRun(services.RunSpec{UserID: f.learner, Lab: &lab, Main: main, Plan: &paymentModels.SubscriptionPlan{}})

	require.ErrorIs(t, err, services.ErrNoBrowserImage)
	assert.Empty(t, recorder.localLabRuns)
}
