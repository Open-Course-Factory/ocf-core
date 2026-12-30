package scenarios_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	auditModels "soli/formations/src/audit/models"
	configModels "soli/formations/src/configuration/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	orgModels "soli/formations/src/organizations/models"
	testTools "soli/formations/tests/testTools"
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
	assert.True(t, run.SelfReported, "its checks run on machines the learner holds")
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

// addInternetGateway gives the browser lab a third machine plugged only into
// an internet switch, as its eth1.
func addInternetGateway(t *testing.T, f labRunFixture) {
	t.Helper()
	wan := models.ScenarioSwitch{ScenarioID: f.lab.ID, Name: "wan", Kind: models.SwitchKindInternet}
	require.NoError(t, f.db.Create(&wan).Error)
	gateway := models.MachineTemplate{Name: "gw", InstanceType: "S", OsType: "deb", IsPublic: true}
	require.NoError(t, f.db.Create(&gateway).Error)
	machine := models.ScenarioMachine{ScenarioID: f.lab.ID, Name: "gw", Order: 2, MachineTemplateID: gateway.ID}
	require.NoError(t, f.db.Create(&machine).Error)
	require.NoError(t, f.db.Create(&models.ScenarioCable{ScenarioID: f.lab.ID, MachineID: machine.ID, Port: "eth1", SwitchID: wan.ID}).Error)
}

// addRelay gives the platform a relay, so that a machine without one is
// refused it, not left without for want of any.
func addRelay(t *testing.T, f labRunFixture) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	t.Setenv(terminalServices.LocalMachineRelaySigningKeyEnv, base64.StdEncoding.EncodeToString(private.Seed()))
	pool := terminalModels.LocalMachineRelayPool{Name: "ours", IsDefault: true}
	require.NoError(t, f.db.Create(&pool).Error)
	relay := terminalModels.LocalMachineRelay{PoolID: pool.ID, URL: "wss://relay-a.example.org/", Enabled: true}
	terminalModels.NewLocalMachineRelayKey(&relay)
	require.NoError(t, f.db.Create(&relay).Error)
}

type bootedMachine struct {
	Name     string            `json:"name"`
	Internet bool              `json:"internet"`
	Layers   []string          `json:"layers"`
	Relay    *json.RawMessage  `json:"relay"`
	Display  string            `json:"display"`
	Apps     []string          `json:"apps"`
	Console  map[string]string `json:"console"`
	NICs     []struct {
		Port   string `json:"port"`
		Switch string `json:"switch"`
	} `json:"nics"`
}

// browserLabMachines launches f and reads its machines from the run's info.
func browserLabMachines(t *testing.T, f labRunFixture) map[string]bootedMachine {
	t.Helper()
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	w := httptest.NewRecorder()
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Lab struct {
			Machines []bootedMachine `json:"machines"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	machines := map[string]bootedMachine{}
	for _, machine := range info.Lab.Machines {
		machines[machine.Name] = machine
	}
	return machines
}

// A machine on the internet switch has the internet when the plan grants it,
// and the network layer as every browser machine; without the plan's network
// its internet cable is not in the run.
func TestLaunchLab_InTheBrowser_InternetFollowsThePlan(t *testing.T) {
	f := newBrowserLabFixture(t)
	addInternetGateway(t, f)
	addRelay(t, f)

	machines := browserLabMachines(t, f)
	gateway := machines["gw"]

	assert.True(t, gateway.Internet)
	assert.NotNil(t, gateway.Relay, "the machine on the internet switch reaches it through a relay")
	assert.Nil(t, machines["router"].Relay, "a machine on lab switches only stays offline")
	require.Len(t, gateway.NICs, 1)
	assert.Equal(t, "wan", gateway.NICs[0].Switch)
	assert.Equal(t, []string{"network"}, gateway.Layers, "every browser machine boots the network layer")

	offline := newBrowserLabFixture(t)
	addInternetGateway(t, offline)
	require.NoError(t, offline.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+offline.learner).
		Update("network_access_enabled", false).Error)

	gateway = browserLabMachines(t, offline)["gw"]

	assert.False(t, gateway.Internet)
	assert.Empty(t, gateway.NICs)
}

// A browser lab one of whose machines is not Debian, the browser's only
// image, is refused as having no compatible environment, as a server with no
// image for it refuses it, and nothing is started.
func TestLaunchLab_InTheBrowser_AMachineOnAnotherDistributionIsRefused(t *testing.T) {
	f := newBrowserLabFixture(t)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("name = ?", "router").Update("os_type", "apk").Error)

	w := f.launch(t)

	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "No compatible environment")
	assert.Empty(t, f.labTerminals(t))
}

// The author is told when setting a lab to the browser that one of its
// machines needs another distribution.
func TestLocalLabRunProblem_AMachineOnAnotherDistribution(t *testing.T) {
	network := models.LabNetwork{Machines: []models.ScenarioMachine{
		{MachineTemplate: &models.MachineTemplate{OsType: "deb"}},
		{Name: "poste", Order: 1, MachineTemplate: &models.MachineTemplate{CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "alpine", OsType: "apk"}}}},
	}}

	reasonKey, problem := models.LocalLabRunProblem(models.ScenarioMachineLocal, network)
	assert.Equal(t, models.LocalLabRunNoImage, reasonKey)
	assert.NotEmpty(t, problem)
	_, problem = models.LocalLabRunProblem(models.ScenarioMachineIncus, network)
	assert.Empty(t, problem)
}

// A By account lab runs in the browser for the plans that make it their
// default (browser_only included): it is held to the same limits, in the
// same words, as a Local one.
func TestLocalLabRunProblem_ByAccountLabBeyondTheBrowser_RefusedLikeALocalOne(t *testing.T) {
	network := models.LabNetwork{Machines: []models.ScenarioMachine{
		{MachineTemplate: &models.MachineTemplate{OsType: "deb"}},
		{Name: "poste", Order: 1, MachineTemplate: &models.MachineTemplate{CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "alpine", OsType: "apk"}}}},
	}}

	reasonKey, problem := models.LocalLabRunProblem(models.ScenarioMachineByAccount, network)
	localKey, localProblem := models.LocalLabRunProblem(models.ScenarioMachineLocal, network)
	assert.Equal(t, models.LocalLabRunNoImage, reasonKey)
	assert.Equal(t, localKey, reasonKey)
	assert.Equal(t, localProblem, problem)
}

// makeRouterADesktop has the lab's other machine show a desktop offering htop,
// with the platform's desktop on.
func makeRouterADesktop(t *testing.T, f labRunFixture) {
	t.Helper()
	require.NoError(t, f.db.Create(&configModels.Feature{Key: terminalServices.LocalMachineDesktopFeatureKey, Name: "y", Enabled: true}).Error)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("name = ?", "router").
		Updates(map[string]any{"machine_display": models.ScenarioMachineDisplayDesktop, "machine_apps": `["htop"]`}).Error)
}

// The page shows each machine of a browser lab run as it asks: a desktop
// workstation as a desktop in the page, with its apps, the others as
// terminals.
func TestLaunchLab_InTheBrowser_InfoShowsEachMachinesDisplay(t *testing.T) {
	f := newBrowserLabFixture(t)
	makeRouterADesktop(t, f)

	machines := browserLabMachines(t, f)

	main, router := machines[f.lab.MainMachine().Name], machines["router"]
	assert.Equal(t, "terminal", main.Display)
	assert.Equal(t, map[string]string{"kind": "in_page"}, main.Console)
	assert.Empty(t, main.Apps)
	assert.Equal(t, "desktop", router.Display)
	assert.Equal(t, map[string]string{"kind": "in_page_desktop"}, router.Console)
	assert.Equal(t, []string{"htop"}, router.Apps)
}

// A run draws its lab's current design. One whose machine became a desktop
// after it started on a server, which shows none, keeps its terminal and its
// console.
func TestRunLab_OnAServer_AMachineMadeADesktopKeepsItsConsole(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	makeRouterADesktop(t, f)
	terminals := f.labTerminals(t)

	lab, err := services.RunLabOf(f.db, f.lab.ID, terminals[f.lab.MainMachine().Name].SessionID)

	require.NoError(t, err)
	require.Len(t, lab.Machines, 2)
	router := lab.Machines[1]
	assert.Equal(t, "terminal", router.Display)
	assert.Empty(t, router.Apps)
	require.NotNil(t, router.Console)
	assert.Equal(t, terminalModels.ConsoleProxied, router.Console.Kind)
}

// Two workstations on one template: the page shows the main machine's desktop
// and the other as a terminal, its console included; with the desktop off,
// both as terminals.
func TestLaunchLab_InTheBrowser_TwoDesktops_TheMainMachinesIsShown(t *testing.T) {
	for _, desktopOn := range []bool{true, false} {
		f := newBrowserLabFixture(t)
		makeRouterADesktop(t, f)
		require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("1 = 1").Update("machine_display", models.ScenarioMachineDisplayDesktop).Error)
		require.NoError(t, f.db.Model(&configModels.Feature{}).Where("key = ?", terminalServices.LocalMachineDesktopFeatureKey).Update("enabled", desktopOn).Error)

		machines := browserLabMachines(t, f)

		main, router := machines[f.lab.MainMachine().Name], machines["router"]
		want, kind := "desktop", "in_page_desktop"
		if !desktopOn {
			want, kind = "terminal", "in_page"
		}
		assert.Equal(t, want, main.Display)
		assert.Equal(t, map[string]string{"kind": kind}, main.Console)
		assert.Equal(t, "terminal", router.Display)
		assert.Equal(t, map[string]string{"kind": "in_page"}, router.Console)
		assert.Empty(t, router.Apps)
	}
}

// A trainer's internet cut reaches a browser lab run: no server is asked, the
// cut is recorded on every machine, and the relay is told to close them all
// (the relay's log push answers them as ended).
func TestBrowserLabRun_TrainerCut_RecordedAndTheRelayClosesIt(t *testing.T) {
	f := newBrowserLabFixture(t)
	require.NoError(t, f.db.AutoMigrate(&auditModels.AuditLog{}), "a trainer's cut is audited")
	addInternetGateway(t, f)
	require.Equal(t, http.StatusOK, f.launch(t).Code, "the run starts")
	machines := f.labTerminals(t)
	gateway := machines["gw"]

	results, err := terminalServices.NewParticipantControlsService(f.db).SetNetwork(
		terminalServices.ControlActor{UserID: "trainer", IsAdmin: true}, f.learner, terminalServices.GlobalControlScope(),
		false, []string{gateway.SessionID})

	require.NoError(t, err)
	assert.NotContains(t, f.tt.otherCalls, "POST /1.0/admin/sessions/"+gateway.SessionID+"/network", "no server holds a browser machine")
	for _, result := range results {
		assert.True(t, result.OK || result.Skipped, "%+v", result)
	}
	var stored terminalModels.Terminal
	require.NoError(t, f.db.First(&stored, "session_id = ?", gateway.SessionID).Error)
	assert.True(t, stored.NetworkDisabled, "the cut is recorded")
	ended, err := terminalServices.EndedLocalMachines(f.db, []string{gateway.SessionID})
	require.NoError(t, err)
	assert.Equal(t, []string{gateway.SessionID}, ended)
}

// A participant whose internet a trainer cut in the launch's organization
// starts a browser lab run cut, as on a server.
func TestBrowserLabRun_CutInTheLaunchOrganization_StartsCut(t *testing.T) {
	f := newBrowserLabFixture(t)
	addInternetGateway(t, f)
	launchOrg := createTestOrg(t, f.db, "cut-owner")
	addOrgMember(t, f.db, launchOrg, f.learner, orgModels.OrgRoleMember)
	cutClass := assignToNewClass(t, f.db, f.learner, privateScenario(t, f.db, "cut-holder", &launchOrg).ID, &launchOrg)
	seatOnTheClass(t, f.db, cutClass, f.learner)
	require.NoError(t, testTools.SeedNetworkCut(f.db, f.learner, cutClass, &launchOrg, "cut-manager"))

	w := f.launchIn(t, launchOrg.String())

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	gateway := f.labTerminals(t)["gw"]
	assert.True(t, terminalModels.IsLocalSessionID(gateway.SessionID), "the run is in the browser")
	assert.True(t, gateway.NetworkDisabled, "the machine starts cut")
}

// A free plan runs labs in the browser only and gives no internet: the
// machine on the internet switch gets no relay, and its internet cable is
// drawn unplugged.
func TestLaunchLab_InTheBrowser_BrowserOnlyPlanWithoutNetworkStaysOffline(t *testing.T) {
	f := newBrowserLabFixture(t)
	addInternetGateway(t, f)
	addRelay(t, f)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Updates(map[string]any{"local_machines": paymentModels.LocalMachinesBrowserOnly, "network_access_enabled": false}).Error)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("machine", models.ScenarioMachineByAccount).Error)

	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	w := httptest.NewRecorder()
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Runtime string `json:"runtime"`
		Lab     struct {
			Machines []bootedMachine `json:"machines"`
			Cables   []struct {
				Machine   string `json:"machine"`
				Switch    string `json:"switch"`
				Connected *bool  `json:"connected"`
			} `json:"cables"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))

	assert.Equal(t, terminalModels.RuntimeBrowser, info.Runtime)
	for _, machine := range info.Lab.Machines {
		assert.False(t, machine.Internet, machine.Name)
		assert.Nil(t, machine.Relay, machine.Name)
	}
	var wan int
	for _, cable := range info.Lab.Cables {
		if cable.Switch == "wan" {
			wan++
			require.NotNil(t, cable.Connected)
			assert.False(t, *cable.Connected, "the internet cable is drawn unplugged")
		}
	}
	assert.Equal(t, 1, wan)
}
