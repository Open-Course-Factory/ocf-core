package scenarios_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/google/uuid"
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

// The page boots a browser lab run from its info: each machine's console in
// the page, its NICs named after the lab's ports with their cables, the image
// layers it needs, and its memory for the device-fit check.
func TestLaunchLab_InTheBrowser_InfoDescribesEachMachineToBoot(t *testing.T) {
	f := newBrowserLabFixture(t)
	learnerUID := 1000
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("name = ?", "router").Update("session_user", learnerUID).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil)
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Runtime string `json:"runtime"`
		Lab     struct {
			Machines []struct {
				Name    string            `json:"name"`
				Console map[string]string `json:"console"`
				NICs    []struct {
					Port      string `json:"port"`
					Switch    string `json:"switch"`
					Vlan      int    `json:"vlan"`
					Connected bool   `json:"connected"`
				} `json:"nics"`
				Internet    bool     `json:"internet"`
				Layers      []string `json:"layers"`
				MemoryMiB   int      `json:"memory_mib"`
				SessionUser *int     `json:"session_user"`
			} `json:"machines"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	assert.Equal(t, "local", info.Runtime)
	require.Len(t, info.Lab.Machines, 2)
	for _, machine := range info.Lab.Machines {
		assert.Equal(t, map[string]string{"kind": "in_page"}, machine.Console, machine.Name)
		require.Len(t, machine.NICs, 1, machine.Name)
		assert.Equal(t, "eth0", machine.NICs[0].Port)
		assert.Equal(t, "lan", machine.NICs[0].Switch)
		assert.Equal(t, 10, machine.NICs[0].Vlan)
		assert.True(t, machine.NICs[0].Connected)
		assert.False(t, machine.Internet)
		assert.Equal(t, []string{"network"}, machine.Layers, machine.Name)
		assert.Positive(t, machine.MemoryMiB, machine.Name)
	}
	assert.Nil(t, info.Lab.Machines[0].SessionUser, "a machine whose template names no console user opens as root, as on Incus")
	assert.Equal(t, &learnerUID, info.Lab.Machines[1].SessionUser)
}

// The device-fit check weighs the whole run: a lab's machines together.
func TestLocalRunMemoryMiB_SumsTheLabsMachines(t *testing.T) {
	f := newBrowserLabFixture(t)
	var lab models.Scenario
	require.NoError(t, services.LabTopologyPreload(f.db).First(&lab, "id = ?", f.lab.ID).Error)

	one := services.LocalMachineMemoryMiB(lab)
	assert.Equal(t, 2*one, services.LocalRunMemoryMiB(lab), "both machines are size S")
}

// Incus names each machine of a lab run after it when it creates it; in the
// browser the engine names each one at its build.
func TestBrowserLabRun_TheBuildNamesEachMachine(t *testing.T) {
	f := newBrowserLabFixture(t)
	main := terminalModels.LocalSessionIDPrefix + "main-" + uuid.NewString()[:8]
	router := terminalModels.LocalSessionIDPrefix + "router-" + uuid.NewString()[:8]
	for name, sessionID := range map[string]string{f.lab.MainMachine().Name: main, "router": router} {
		require.NoError(t, f.db.Create(&terminalModels.Terminal{SessionID: sessionID, UserID: f.learner, State: terminalModels.StateRunning,
			ExpiresAt: time.Now().Add(time.Hour), Backend: terminalModels.LocalBackend, LabRunID: "browser-run", LabMachine: name}).Error)
	}
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("name = ?", "router").Update("setup_script", "echo router-setup").Error)
	machines := &concurrentExecRecorder{}

	session, err := services.NewScenarioSessionService(f.db, &mockFlagService{}, machines).StartScenario(f.learner, f.lab.ID, main, "")
	require.NoError(t, err)
	require.Equal(t, "active", waitForSetupDone(t, f.db, session.ID))

	named := map[string]string{}
	for sessionID, command := range machines.commands() {
		if strings.Contains(command, "/etc/hostname") {
			named[sessionID] = command
		}
	}
	assert.Contains(t, named[main], "hostname "+f.lab.MainMachine().Name)
	assert.Contains(t, named[router], "hostname router")
}

// concurrentExecRecorder runs nothing and keeps the last command each
// terminal was asked, safe for the machine setups a lab run runs side by side.
type concurrentExecRecorder struct {
	mu   sync.Mutex
	last map[string]string
}

func (r *concurrentExecRecorder) ExecInContainer(sessionID string, command []string, _ map[string]string, _ int) (int, string, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		r.last = map[string]string{}
	}
	if joined := strings.Join(command, " "); strings.Contains(joined, "/etc/hostname") {
		r.last[sessionID] = joined
	}
	return 0, "", "", nil
}

func (r *concurrentExecRecorder) commands() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.last)
}

func (r *concurrentExecRecorder) PushFile(string, string, string, string) error { return nil }
func (r *concurrentExecRecorder) WriteToConsole(string, string) error           { return nil }
func (r *concurrentExecRecorder) VerifyStep(string, *models.ScenarioStep) (bool, string, error) {
	return true, "", nil
}
