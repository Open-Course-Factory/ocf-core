package scenarios_test

// A lab of several machines runs as one lab run on tt-backend (POST
// /1.0/labs): every machine a session, the main one the run's terminal. A lab
// of one machine keeps the single session it always had.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	configModels "soli/formations/src/configuration/models"
	entityManagementModels "soli/formations/src/entityManagement/models"
	groupModels "soli/formations/src/groups/models"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// labTTBackend is a fake tt-backend that runs labs: it records the lab run
// requests, the single sessions, the commands run per session and the
// deletions.
type labTTBackend struct {
	mu             sync.Mutex
	labBodies      []map[string]any
	sessionCalls   int
	execs          []labExec
	deletedLabs    []string
	deletedSess    []string
	nics           []string
	otherCalls     []string
	labStatus      int                 // answer POST /1.0/labs with this status when set
	labStatusBody  string              // and this body
	labRefusals    int                 // refuse that many lab runs for the key's budget first
	ramAvailableGB float64             // the host's free RAM, 16 GB when unset
	onExec         func(script string) // called on each command run, when set
	onLab          func()              // called on each lab run asked for, before it is answered, when set
	nicStatus      int                 // answer a port's rewiring with this status when set
	labStateStatus int                 // answer GET /1.0/labs/{id} with this status when set
	noRewiring     bool                // a backend on Incus < 6.21: refuses cable cuts, says so on GET
	catalogStatus  int                 // answer GET /1.0/distributions with this status when set
	machineOf      map[string]string   // each lab session's machine
	unplugged      map[string]bool     // "machine/port" the learner unplugged
	cutMachines    map[string]bool     // machines whose internet a trainer cut
	backends       []map[string]any    // answer GET /1.0/backends with these when set
	failScript     string              // exec fails on the session last sent a script that contains this, when set
	lostBuildOf    string              // the machine whose template build tt-backend lost, when set
}

type labExec struct {
	sessionID string
	script    string
	env       map[string]string
}

func (tt *labTTBackend) scriptsOn(sessionID string) []string {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	var scripts []string
	for _, e := range tt.execs {
		if e.sessionID == sessionID {
			scripts = append(scripts, e.script)
		}
	}
	return scripts
}

func newLabTTBackend(t *testing.T) *labTTBackend {
	t.Helper()
	tt := &labTTBackend{machineOf: map[string]string{}, unplugged: map[string]bool{}, cutMachines: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/metrics":
			tt.mu.Lock()
			available := tt.ramAvailableGB
			tt.mu.Unlock()
			if available == 0 {
				available = 16
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ram_available_gb": available, "ram_total_gb": 32.0, "ram_percent": 10.0})
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/admin/template-builds":
			var request struct {
				Hash string `json:"hash"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			tt.mu.Lock()
			tt.otherCalls = append(tt.otherCalls, r.Method+" "+r.URL.Path)
			tt.mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"hash": request.Hash, "status": "building"})
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/backends" && tt.backends != nil:
			_ = json.NewEncoder(w).Encode(tt.backends)
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/distributions" && tt.catalogStatus != 0:
			w.WriteHeader(tt.catalogStatus)
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/distributions":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"name": "debian", "prefix": "deb", "os_type": "deb", "is_global": true,
				"min_size_key": "XS", "default_size_key": "S", "supported_features": []string{"network"},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/sizes":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"key": "XS", "name": "Extra Small", "cpu": 1, "memory": "256MiB", "disk": "1GiB", "sort_order": 0},
				{"key": "S", "name": "Small", "cpu": 1, "memory": "512MiB", "disk": "2GiB", "sort_order": 1},
				{"key": "M", "name": "Medium", "cpu": 1, "memory": "1GiB", "disk": "5GiB", "sort_order": 2},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/features":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"key": "network", "name": "Network"}})
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/terms":
			_ = json.NewEncoder(w).Encode(map[string]any{"terms": "accepted", "hash": "deadbeef"})
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/labs":
			tt.answerLab(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/sessions":
			tt.mu.Lock()
			tt.sessionCalls++
			tt.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "single-" + uuid.NewString(), "status": 0,
				"expires_at": time.Now().Add(time.Hour).Unix(), "backend": "local"})
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/exec":
			var body struct {
				SessionID string            `json:"session_id"`
				Command   []string          `json:"command"`
				Env       map[string]string `json:"env"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			tt.mu.Lock()
			tt.execs = append(tt.execs, labExec{sessionID: body.SessionID, script: strings.Join(body.Command, " "), env: body.Env})
			onExec := tt.onExec
			exitCode := 0
			if tt.failScript != "" && slices.ContainsFunc(tt.execs, func(e labExec) bool {
				return e.sessionID == body.SessionID && strings.Contains(e.script, tt.failScript)
			}) {
				exitCode = 1
			}
			tt.mu.Unlock()
			if onExec != nil {
				onExec(strings.Join(body.Command, " "))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"exit_code": exitCode, "stdout": "", "stderr": ""})
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/file-push":
			var body struct {
				SessionID string `json:"session_id"`
				Content   string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			tt.mu.Lock()
			tt.execs = append(tt.execs, labExec{sessionID: body.SessionID, script: body.Content})
			tt.mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/1.0/labs/"):
			tt.mu.Lock()
			body, _ := io.ReadAll(r.Body)
			tt.nics = append(tt.nics, r.URL.Path+" "+string(body))
			if tt.noRewiring {
				tt.mu.Unlock()
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"code":"cable_cut_unsupported","error":"Cutting a lab cable needs Incus 6.21 or later; this server runs Incus 6.0.0"}`))
				return
			}
			status := tt.nicStatus
			if status == 0 {
				// /1.0/labs/{id}/machines/{name}/nics/{port}
				parts := strings.Split(r.URL.Path, "/")
				var nic struct {
					Connected bool `json:"connected"`
				}
				_ = json.Unmarshal(body, &nic)
				tt.unplugged[parts[5]+"/"+parts[7]] = !nic.Connected
			}
			tt.mu.Unlock()
			if status != 0 {
				w.WriteHeader(status)
			}
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/1.0/labs/"):
			tt.answerLabState(w, strings.TrimPrefix(r.URL.Path, "/1.0/labs/"))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/1.0/admin/sessions/") && strings.HasSuffix(r.URL.Path, "/network"):
			var toggle struct {
				Enabled bool `json:"enabled"`
			}
			_ = json.NewDecoder(r.Body).Decode(&toggle)
			tt.mu.Lock()
			tt.otherCalls = append(tt.otherCalls, r.Method+" "+r.URL.Path)
			tt.cutMachines[tt.machineOf[strings.Split(r.URL.Path, "/")[4]]] = !toggle.Enabled
			tt.mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/1.0/labs/"):
			tt.mu.Lock()
			tt.deletedLabs = append(tt.deletedLabs, strings.TrimPrefix(r.URL.Path, "/1.0/labs/"))
			tt.mu.Unlock()
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/1.0/sessions/"):
			tt.mu.Lock()
			tt.deletedSess = append(tt.deletedSess, strings.TrimPrefix(r.URL.Path, "/1.0/sessions/"))
			tt.mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		default:
			tt.mu.Lock()
			tt.otherCalls = append(tt.otherCalls, r.Method+" "+r.URL.Path)
			tt.mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	configureTTServerForPersistence(t, srv.URL)
	return tt
}

// answerLab records the lab run and answers it as tt-backend does: one
// session per machine, in request order, named after the machine.
func (tt *labTTBackend) answerLab(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	tt.mu.Lock()
	tt.labBodies = append(tt.labBodies, body)
	status, statusBody, onLab := tt.labStatus, tt.labStatusBody, tt.onLab
	if tt.labRefusals > 0 {
		tt.labRefusals--
		status, statusBody = http.StatusTooManyRequests, `{"error":"budget_exhausted","axis":"cpu"}`
	}
	if build := labMachineBuild(body, tt.lostBuildOf); build != nil {
		status, statusBody = http.StatusConflict, fmt.Sprintf("machine %q: template_build_missing: no ready build %v on this backend\n", tt.lostBuildOf, build)
	}
	tt.mu.Unlock()
	if onLab != nil {
		onLab()
	}
	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(statusBody))
		return
	}
	var sessions []map[string]any
	tt.mu.Lock()
	for _, m := range body["machines"].([]any) {
		machine := m.(map[string]any)
		name := machine["name"].(string)
		id := "sess-" + name + "-" + uuid.NewString()[:8]
		tt.machineOf[id] = name
		applied := map[string]any{}
		if build, ok := machine["template_build"]; ok {
			applied["template_build"] = build
		}
		sessions = append(sessions, map[string]any{"id": id, "name": name, "applied_config": applied,
			"instance_name": "inst-" + name, "status": 0, "expires_at": time.Now().Add(time.Hour).Unix(), "backend": "local"})
	}
	tt.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"lab_id": "lab-" + uuid.NewString()[:8], "sessions": sessions})
}

// labMachineBuild is the template build the named machine of a lab run body
// asks for, nil when it asks for none.
func labMachineBuild(body map[string]any, name string) any {
	machines, _ := body["machines"].([]any)
	for _, m := range machines {
		if machine := m.(map[string]any); machine["name"] == name {
			return machine["template_build"]
		}
	}
	return nil
}

// answerLabState answers GET /1.0/labs/{id} as tt-backend does, from the
// last lab run asked for: each port of each machine and whether it is
// connected, which an unplugged cable and a trainer's internet cut are not.
func (tt *labTTBackend) answerLabState(w http.ResponseWriter, labID string) {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	if tt.labStateStatus != 0 {
		w.WriteHeader(tt.labStateStatus)
		_, _ = w.Write([]byte(`{"error":"backend unavailable"}`))
		return
	}
	body := tt.labBodies[len(tt.labBodies)-1]
	internet := map[string]bool{}
	for _, sw := range body["switches"].([]any) {
		internet[sw.(map[string]any)["name"].(string)] = sw.(map[string]any)["kind"] == "internet"
	}
	ports := []map[string]any{}
	for _, m := range body["machines"].([]any) {
		machine := m.(map[string]any)
		name := machine["name"].(string)
		nics, _ := machine["nics"].([]any)
		for _, n := range nics {
			nic := n.(map[string]any)
			port := nic["port"].(string)
			cut := internet[nic["switch"].(string)] && tt.cutMachines[name]
			connected := !tt.unplugged[name+"/"+port] && !cut
			ports = append(ports, map[string]any{"lab_id": labID, "machine": name, "port": port, "connected": connected})
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"lab_id": labID, "rewiring_supported": !tt.noRewiring, "ports": ports})
}

// labRunFixture is a learner whose plan holds a lab of two S machines, the
// machine_templates switch on, multi_machine_labs as given, and a public lab: the main machine and a router
// on a LAN switch, its one step run on the router.
type labRunFixture struct {
	db      *gorm.DB
	learner string
	lab     *models.Scenario
	tt      *labTTBackend
}

func newLabRunFixture(t *testing.T, multiMachineLabs bool) labRunFixture {
	t.Helper()
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	switchMultiMachineLabs(t, db, multiMachineLabs)
	learner := "lab-learner-" + uuid.NewString()[:8]
	plan := &paymentModels.SubscriptionPlan{BaseModel: entityManagementModels.BaseModel{ID: uuid.New()}, Name: "Lab plan " + learner,
		Priority: 10, MaxSessionDurationMinutes: 60, MaxCPU: 8000, MaxMemoryMB: 8192, IsActive: true,
		BillingInterval: "month", Currency: "eur", NetworkAccessEnabled: true}
	require.NoError(t, db.Create(plan).Error)
	require.NoError(t, db.Create(&paymentModels.UserSubscription{UserID: learner, SubscriptionPlanID: plan.ID, Status: "active",
		SubscriptionType: "personal", CurrentPeriodStart: time.Now(), CurrentPeriodEnd: time.Now().AddDate(1, 0, 0)}).Error)
	seedPersistenceUserKey(t, db, learner)

	lab := &models.Scenario{Name: "lab-run-" + uuid.NewString()[:8], Title: "Lab run", IsPublic: true, CreatedByID: "author",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "S", OsType: "deb", SetupScript: "echo main-setup", ShellPrompt: "main$ "})}
	require.NoError(t, db.Create(lab).Error)
	router := models.MachineTemplate{Name: "router", InstanceType: "S", OsType: "deb", SetupScript: "echo router-setup", IsPublic: true, ShellPrompt: "router# "}
	require.NoError(t, db.Create(&router).Error)
	routerMachine := models.ScenarioMachine{ScenarioID: lab.ID, Name: "router", Order: 1, MachineTemplateID: router.ID}
	require.NoError(t, db.Create(&routerMachine).Error)
	lan := models.ScenarioSwitch{ScenarioID: lab.ID, Name: "lan", Kind: models.SwitchKindLab}
	require.NoError(t, db.Create(&lan).Error)
	for _, machineID := range []uuid.UUID{lab.MainMachine().ID, routerMachine.ID} {
		require.NoError(t, db.Create(&models.ScenarioCable{ScenarioID: lab.ID, MachineID: machineID, Port: "eth0", SwitchID: lan.ID, Vlan: 10}).Error)
	}
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: lab.ID, Order: 0, Title: "Route", StepType: "terminal",
		Machine: "router", BackgroundScript: "echo router-step", VerifyScript: "echo router-verify"}).Error)
	return labRunFixture{db: db, learner: learner, lab: lab, tt: newLabTTBackend(t)}
}

// launch launches the lab as the learner and waits for its build to settle,
// so no background build outlives the test.
func (f labRunFixture) launch(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", f.learner)
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	ctrl := scenarioController.NewScenarioLaunchController(f.db)
	router.POST("/api/v1/scenario-sessions/launch", paymentMiddleware.InjectOrgContext(),
		paymentMiddleware.InjectEffectivePlan(paymentServices.NewEffectivePlanService(f.db)), paymentMiddleware.RequirePlan(), ctrl.LaunchScenario)
	body, _ := json.Marshal(map[string]string{"scenario_id": f.lab.ID.String()})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scenario-sessions/launch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	f.waitForTheBuild(t)
	return w
}

func (f labRunFixture) labTerminals(t *testing.T) map[string]terminalModels.Terminal {
	t.Helper()
	var terminals []terminalModels.Terminal
	require.NoError(t, f.db.Where("user_id = ? AND lab_run_id <> ''", f.learner).Find(&terminals).Error)
	byMachine := map[string]terminalModels.Terminal{}
	for _, terminal := range terminals {
		byMachine[terminal.LabMachine] = terminal
	}
	return byMachine
}

func TestLaunchLab_SeveralMachines_OneLabRunAndATerminalPerMachine(t *testing.T) {
	f := newLabRunFixture(t, true)

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, f.tt.labBodies, 1, "one lab run")
	assert.Zero(t, f.tt.sessionCalls, "no single session")
	machines := f.tt.labBodies[0]["machines"].([]any)
	require.Len(t, machines, 2)
	main := machines[0].(map[string]any)
	assert.Equal(t, f.lab.MainMachine().Name, main["name"])
	assert.Equal(t, []any{map[string]any{"port": "eth0", "switch": "lan", "vlan": float64(10)}}, main["nics"])
	assert.Equal(t, []any{map[string]any{"name": "lan", "kind": "lab"}}, f.tt.labBodies[0]["switches"])

	terminals := f.labTerminals(t)
	require.Len(t, terminals, 2)
	assert.Equal(t, terminals["router"].LabRunID, terminals[f.lab.MainMachine().Name].LabRunID)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	require.NotNil(t, run.TerminalSessionID)
	assert.Equal(t, terminals[f.lab.MainMachine().Name].SessionID, *run.TerminalSessionID, "the run's terminal is the main machine's")
}

func TestLaunchLab_OneMachineOnNoSwitch_KeepsTheLoneSession(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Where("scenario_id = ?", f.lab.ID).Delete(&models.ScenarioCable{}).Error)
	require.NoError(t, f.db.Where("scenario_id = ?", f.lab.ID).Delete(&models.ScenarioSwitch{}).Error)
	require.NoError(t, f.db.Where("scenario_id = ? AND name = ?", f.lab.ID, "router").Delete(&models.ScenarioMachine{}).Error)
	require.NoError(t, f.db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", f.lab.ID).Update("machine", "").Error)

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.tt.sessionCalls, "a lone session, as before")
	assert.Empty(t, f.tt.labBodies)
	assert.Empty(t, f.labTerminals(t))
}

func TestLaunchLab_SwitchOff_RefusedBeforeAnythingStarts(t *testing.T) {
	f := newLabRunFixture(t, false)

	w := f.launch(t)

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "multi_machine_labs_off")
	assert.Empty(t, f.tt.labBodies, "tt-backend is never asked")
	var runs int64
	require.NoError(t, f.db.Model(&models.ScenarioSession{}).Where("user_id = ?", f.learner).Count(&runs).Error)
	assert.Zero(t, runs)
}

// No plan caps a lab's machine count: a lab of two launches when both fit
// the budget.
func TestLaunchLab_SeveralMachines_LaunchWhenTheBudgetFits(t *testing.T) {
	f := newLabRunFixture(t, true)

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Len(t, f.labTerminals(t), 2)
}

func TestLaunchLab_TTBackendBusyWithAnotherRun_AsksToRetryAndCountsNothing(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.tt.labStatus, f.tt.labStatusBody = http.StatusTooManyRequests, `{"error":"lab_run_in_progress"}`

	w := f.launch(t)

	assert.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "retry")
	assert.Contains(t, w.Body.String(), `"reason":"lab_run_in_progress"`)
	var counting int64
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("user_id = ? AND state <> ?", f.learner, terminalModels.StateDeleted).Count(&counting).Error)
	assert.Zero(t, counting, "every machine's reservation is released")
}

// The run is weighed as a whole: two machines of size S against a budget
// that holds one.
func TestLaunchLab_BudgetForOneMachineOnly_Refused(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Updates(map[string]any{"max_cpu": 1000, "max_memory_mb": 600}).Error)

	w := f.launch(t)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "budget")
	assert.Empty(t, f.tt.labBodies)
}

// Ending the run's terminal ends the whole lab run: one DELETE /1.0/labs/{id},
// every machine's row deleted so none keeps its budget.
func TestLabRun_DeletingTheMainTerminal_DeletesTheWholeRun(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	terminals := f.labTerminals(t)
	main := terminals[f.lab.MainMachine().Name]

	require.NoError(t, terminalServices.NewTerminalTrainerService(f.db).DeleteSession(main.SessionID))

	assert.Equal(t, []string{main.LabRunID}, f.tt.deletedLabs)
	assert.Empty(t, f.tt.deletedSess, "no machine is deleted on its own")
	for name, terminal := range f.labTerminals(t) {
		assert.Equal(t, terminalModels.StateDeleted, terminal.State, name)
	}
}

// Each machine is built by its own template's setup script; a step's scripts
// run on the machine it names.
func TestLaunchLab_SetupAndStepScriptsRunOnTheirMachine(t *testing.T) {
	f := newLabRunFixture(t, true)

	require.Equal(t, http.StatusOK, f.launch(t).Code)

	terminals := f.labTerminals(t)
	main, router := terminals[f.lab.MainMachine().Name].SessionID, terminals["router"].SessionID
	require.Eventually(t, func() bool {
		return strings.Contains(strings.Join(f.tt.scriptsOn(router), "\n"), "router-step")
	}, 5*time.Second, 20*time.Millisecond, "the step's script runs on the router")
	mainScripts, routerScripts := strings.Join(f.tt.scriptsOn(main), "\n"), strings.Join(f.tt.scriptsOn(router), "\n")
	assert.Contains(t, mainScripts, "main-setup")
	assert.NotContains(t, mainScripts, "router-setup")
	assert.NotContains(t, mainScripts, "router-step")
	assert.Contains(t, routerScripts, "router-setup")
}

func TestLabRun_VerifyRunsOnTheStepsMachine(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	require.Eventually(t, func() bool {
		var reloaded models.ScenarioSession
		return f.db.First(&reloaded, "id = ?", run.ID).Error == nil && reloaded.Status != "provisioning"
	}, 5*time.Second, 20*time.Millisecond)

	_, err := services.NewScenarioSessionService(f.db, services.NewFlagService(), services.NewVerificationService()).VerifyCurrentStep(run.ID)
	require.NoError(t, err)

	router := f.labTerminals(t)["router"].SessionID
	assert.Contains(t, strings.Join(f.tt.scriptsOn(router), "\n"), "router-verify")
}

// Every machine gives back its build-time features once the run is built.
func TestLaunchLab_EveryMachineEndsItsBuildWindow(t *testing.T) {
	f := newLabRunFixture(t, true)

	require.Equal(t, http.StatusOK, f.launch(t).Code)

	for name, terminal := range f.labTerminals(t) {
		path := "POST /1.0/sessions/" + terminal.SessionID + "/build-complete"
		assert.Eventually(t, func() bool {
			f.tt.mu.Lock()
			defer f.tt.mu.Unlock()
			return slices.Contains(f.tt.otherCalls, path)
		}, 5*time.Second, 20*time.Millisecond, name)
	}
}

func (f labRunFixture) setPort(t *testing.T, runID uuid.UUID, userID, machine, port string, connected bool) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	ctrl := scenarioController.NewScenarioProgressController(f.db)
	router.POST("/api/v1/scenario-sessions/:id/machines/:name/ports/:port", ctrl.SetLabPort)
	body, _ := json.Marshal(map[string]bool{"connected": connected})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/scenario-sessions/"+runID.String()+"/machines/"+machine+"/ports/"+port, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestLabRun_Rewiring_OnlyWhenTheLabAllowsIt(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	assert.Equal(t, http.StatusForbidden, f.setPort(t, run.ID, f.learner, "router", "eth0", false).Code, "rewiring is off by default")
	assert.Empty(t, f.tt.nics)

	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("allow_rewiring", true).Error)
	assert.Equal(t, http.StatusNotFound, f.setPort(t, run.ID, f.learner, "router", "eth7", false).Code, "no such cable")
	w := f.setPort(t, run.ID, f.learner, "router", "eth0", false)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	labRunID := f.labTerminals(t)["router"].LabRunID
	require.Len(t, f.tt.nics, 1)
	assert.Equal(t, "/1.0/labs/"+labRunID+"/machines/router/nics/eth0 {\"connected\":false}", f.tt.nics[0])
}

// The learner page draws the lab and opens one terminal per machine from the
// run's info.
func TestLabRun_SessionInfo_DescribesTheLabAndItsTerminals(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil)
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Lab *struct {
			AllowRewiring bool `json:"allow_rewiring"`
			Machines      []struct {
				Name              string `json:"name"`
				Order             int    `json:"order"`
				TerminalSessionID string `json:"terminal_session_id"`
			} `json:"machines"`
			Switches []struct {
				Name string `json:"name"`
				Kind string `json:"kind"`
			} `json:"switches"`
			Cables []struct {
				Machine string `json:"machine"`
				Port    string `json:"port"`
				Switch  string `json:"switch"`
				Vlan    int    `json:"vlan"`
			} `json:"cables"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	require.NotNil(t, info.Lab)
	terminals := f.labTerminals(t)
	require.Len(t, info.Lab.Machines, 2)
	assert.Equal(t, f.lab.MainMachine().Name, info.Lab.Machines[0].Name)
	assert.Equal(t, terminals[f.lab.MainMachine().Name].SessionID, info.Lab.Machines[0].TerminalSessionID)
	assert.Equal(t, "router", info.Lab.Machines[1].Name)
	assert.Equal(t, terminals["router"].SessionID, info.Lab.Machines[1].TerminalSessionID)
	require.Len(t, info.Lab.Switches, 1)
	assert.Equal(t, "lan", info.Lab.Switches[0].Name)
	require.Len(t, info.Lab.Cables, 2)
	assert.Equal(t, 10, info.Lab.Cables[0].Vlan)
}

// The teacher dashboard lists each lab run's machines, read for many runs at
// once: the main machine first.
func TestRunMachinesOf_ListsEachLabRunsMachines(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	terminals := f.labTerminals(t)
	main := terminals[f.lab.MainMachine().Name].SessionID

	got, err := services.RunMachinesOf(f.db, []string{main, "lone-terminal"})

	require.NoError(t, err)
	assert.Equal(t, []services.LabRunMachine{
		{Name: f.lab.MainMachine().Name, TerminalSessionID: main},
		{Name: "router", TerminalSessionID: terminals["router"].SessionID},
	}, got[main])
	assert.NotContains(t, got, "lone-terminal", "a run that is no lab run lists none")
}

// Any machine's terminal leads to its run: the console of the router finds
// the run as the main machine's does.
func TestLabRun_FindSessionByAnyMachinesTerminal(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	found, err := services.NewScenarioSessionService(f.db, services.NewFlagService(), services.NewVerificationService()).
		FindSessionByTerminal(f.labTerminals(t)["router"].SessionID)

	require.NoError(t, err)
	assert.Equal(t, run.ID, found.ID)
}

// A class start creates one machine per learner: a lab of several machines is
// launched by each learner instead, never half-started.
func TestBulkStart_LabOfSeveralMachines_Refused(t *testing.T) {
	f := newLabRunFixture(t, true)
	tt := newCapturingTTService()
	dashSvc := services.NewTeacherDashboardService(f.db, tt,
		services.NewScenarioSessionService(f.db, &mockFlagService{}, &mockVerificationService{}))

	group := groupModels.ClassGroup{Name: "lab-class", DisplayName: "Lab class", OwnerUserID: "trainer"}
	require.NoError(t, f.db.Omit("Metadata").Create(&group).Error)

	_, err := dashSvc.BulkStartScenario(group.ID, f.lab.ID, services.ScenarioProvisioning{Distribution: "debian", Size: "s"}, 0, "trainer")

	require.ErrorIs(t, err, services.ErrBulkStartLabRun)
}

// Each machine gets its own template's shell prompt, as the main machine does.
func TestLaunchLab_EachMachineGetsItsTemplatesShellPrompt(t *testing.T) {
	f := newLabRunFixture(t, true)

	require.Equal(t, http.StatusOK, f.launch(t).Code)

	prompt := func(ps1 string) string { return base64.StdEncoding.EncodeToString([]byte("PS1='" + ps1 + "'\n")) }
	terminals := f.labTerminals(t)
	main, router := terminals[f.lab.MainMachine().Name].SessionID, terminals["router"].SessionID
	require.Eventually(t, func() bool {
		return strings.Contains(strings.Join(f.tt.scriptsOn(router), "\n"), prompt("router# "))
	}, 5*time.Second, 20*time.Millisecond, "the router gets its prompt")
	assert.Contains(t, strings.Join(f.tt.scriptsOn(main), "\n"), prompt("main$ "))
	assert.NotContains(t, strings.Join(f.tt.scriptsOn(main), "\n"), prompt("router# "))
}

// The learner page opens the current step on the machine it runs on.
func TestLabRun_CurrentStepNamesItsMachine(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	sessionSvc := services.NewScenarioSessionService(f.db, services.NewFlagService(), services.NewVerificationService())
	require.Eventually(t, func() bool {
		var reloaded models.ScenarioSession
		return f.db.First(&reloaded, "id = ?", run.ID).Error == nil && reloaded.Status != "provisioning"
	}, 5*time.Second, 20*time.Millisecond)

	current, err := sessionSvc.GetCurrentStep(run.ID)
	require.NoError(t, err)
	assert.Equal(t, "router", current.Machine)
	byOrder, err := sessionSvc.GetStepByOrder(run.ID, 0)
	require.NoError(t, err)
	assert.Equal(t, "router", byOrder.Machine)
}

// waitForTheBuild waits until the learner's runs leave provisioning, so no
// background build outlives the test.
func (f labRunFixture) waitForTheBuild(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		var building int64
		return f.db.Model(&models.ScenarioSession{}).Where("user_id = ? AND status = ?", f.learner, "provisioning").
			Count(&building).Error == nil && building == 0
	}, 5*time.Second, 20*time.Millisecond, "the run's build settles")
}

// A lab that keeps port exposure off keeps it off on every machine.
func TestLabRun_PortExposure_RefusedOnEveryMachineOfALabThatForbidsIt(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Create(&configModels.Feature{Key: terminalServices.PortExposureFeatureKey, Name: "x", Enabled: true}).Error)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Update("port_exposure_enabled", true).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("user_id = ?", f.learner).
		Update("composed_features", `{"network":true}`).Error)
	svc := terminalServices.NewTerminalTrainerService(f.db)

	for name, terminal := range f.labTerminals(t) {
		_, err := svc.CreateExposedPort(terminal.SessionID, 8080)
		var disallows *terminalServices.ScenarioDisallowsError
		assert.True(t, stderrors.As(err, &disallows), "%s: %v", name, err)
	}
}

// A plan without exposed ports may still publish one of a server-trial lab
// that allows it: the showcase lets a free learner try what the paid plans
// give. Without the server trial, the plan refuses.
func TestLabRun_PortExposure_AServerTrialLabPassesThePlan(t *testing.T) {
	for trial, plansRefusal := range map[bool]bool{true: false, false: true} {
		f := newLabRunFixture(t, true)
		require.NoError(t, f.db.Create(&configModels.Feature{Key: terminalServices.PortExposureFeatureKey, Name: "x", Enabled: true}).Error)
		require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).
			Updates(map[string]any{"port_exposure_allowed": true, "server_trial": trial}).Error)
		require.Equal(t, http.StatusOK, f.launch(t).Code)
		require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("user_id = ?", f.learner).
			Update("composed_features", `{"network":true}`).Error)
		svc := terminalServices.NewTerminalTrainerService(f.db)

		for name, terminal := range f.labTerminals(t) {
			_, err := svc.CreateExposedPort(terminal.SessionID, 8080)
			var planRefused *terminalServices.PlanDisabledError
			assert.Equal(t, plansRefusal, stderrors.As(err, &planRefused), "trial=%v %s: %v", trial, name, err)
		}
	}
}

type consoleRecorder struct {
	mockVerificationService
	mu     sync.Mutex
	writes []string
}

func (c *consoleRecorder) WriteToConsole(sessionID, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, sessionID+": "+text)
	return nil
}

// A step's pending foreground script waits for its own machine's console: the
// main machine's attaching first leaves it pending.
func TestLabRun_PendingForeground_TypedOnlyIntoItsMachinesConsole(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", f.lab.ID).
		Update("foreground_script", "echo router-fg").Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	rec := &consoleRecorder{}
	svc := services.NewScenarioSessionService(f.db, services.NewFlagService(), rec)
	terminals := f.labTerminals(t)
	main, router := terminals[f.lab.MainMachine().Name].SessionID, terminals["router"].SessionID

	svc.DeliverPendingForeground(main)
	assert.Empty(t, rec.writes, "not into the main machine")

	svc.DeliverPendingForeground(router)
	assert.Equal(t, []string{router + ": echo router-fg"}, rec.writes)
}

// A key whose tt-backend budget fell behind the plan is refreshed and the lab
// run asked once more, as a lone session is.
func TestLaunchLab_KeyBudgetRefusal_RefreshedAndRetriedOnce(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.tt.labRefusals = 1
	require.NoError(t, f.db.Model(&terminalModels.UserTerminalKey{}).Where("user_id = ?", f.learner).
		Update("terminal_trainer_key_id", 7).Error)

	w := f.launch(t)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Len(t, f.tt.labBodies, 2, "refused once, retried once")
}

// Every action of a step runs on the step's machine, with that machine's
// environment: the router's session user, the author's verify test.
func TestLabRun_StepActionsRunOnTheStepsMachineWithItsEnvironment(t *testing.T) {
	f := newLabRunFixture(t, true)
	routerUID := 1001
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("name = ?", "router").Update("session_user", routerUID).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	router := f.labTerminals(t)["router"].SessionID

	f.tt.mu.Lock()
	var stepEnv map[string]string
	for _, e := range f.tt.execs {
		if e.sessionID == router && strings.Contains(e.script, "router-step") {
			stepEnv = e.env
		}
	}
	f.tt.mu.Unlock()
	assert.Equal(t, "1001", stepEnv["OCF_SESSION_USER"], "the step's script runs as the router's session user")

	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	svc := services.NewScenarioSessionService(f.db, services.NewFlagService(), services.NewVerificationService())
	_, err := svc.TestVerifyScript(&run, "echo author-test")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(f.tt.scriptsOn(router), "\n"), "author-test", "the author's test runs on the current step's machine")
}

// The run's machines land on one host together: their summed RAM must fit it.
func TestLaunchLab_HostWithRoomForOneMachineOnly_Refused(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.tt.ramAvailableGB = 2.2 // spare 2.2 - 5% of 32 GB = 0.6 GB: one S (512 MiB), not two

	w := f.launch(t)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Empty(t, f.tt.labBodies, "tt-backend is never asked")
}

// A run abandoned before its machines are set up sets none of them up: here,
// while the main machine's shell prompt is written.
func TestLabRun_AbandonedBeforeTheSetups_NoOtherMachineBuilt(t *testing.T) {
	f := newLabRunFixture(t, true)
	mainPrompt := base64.StdEncoding.EncodeToString([]byte("PS1='main$ '\n"))
	f.tt.onExec = func(script string) {
		if strings.Contains(script, mainPrompt) {
			f.db.Model(&models.ScenarioSession{}).Where("user_id = ?", f.learner).Update("status", "abandoned")
		}
	}
	require.Equal(t, http.StatusOK, f.launch(t).Code)

	assert.NotContains(t, strings.Join(f.tt.scriptsOn(f.labTerminals(t)["router"].SessionID), "\n"), "router-setup")
}

// The wait the learner is told covers every machine's setup.
func TestLabRun_ProvisioningTimeout_CoversTheOtherMachinesSetups(t *testing.T) {
	f := newLabRunFixture(t, true)
	svc := services.NewScenarioSessionService(f.db, services.NewFlagService(), services.NewVerificationService())
	run := models.ScenarioSession{ScenarioID: f.lab.ID, UserID: f.learner, Status: "provisioning", CurrentStep: 0}
	lab := svc.CurrentStepProvisioningTimeout(&run)

	require.NoError(t, f.db.Where("scenario_id = ? AND name = ?", f.lab.ID, "router").Delete(&models.ScenarioMachine{}).Error)
	lone := svc.CurrentStepProvisioningTimeout(&run)

	assert.Equal(t, 2*lone, lab, "one more batch of setups, as long as the first")
}

// tt-backend ends the whole lab when any of its machines goes: once the sync
// finds every machine gone, the run is offered a rebuild, as a lone run whose
// container vanished.
func TestLabRun_EveryMachineGoneOnTtBackend_RunOfferedARebuild(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)

	_, err := terminalServices.NewTerminalTrainerService(f.db).SyncUserSessions(f.learner)
	require.NoError(t, err)

	for machine, terminal := range f.labTerminals(t) {
		assert.Equal(t, terminalModels.StateDeleted, terminal.State, "machine %s", machine)
	}
	runs, err := services.NewScenarioSessionService(f.db, services.NewFlagService(), services.NewVerificationService()).
		GetResumableRuns(f.learner, []uuid.UUID{f.lab.ID})
	require.NoError(t, err)
	assert.Equal(t, services.ResumeModeRebuild, runs[f.lab.ID].Mode)
}

// Rebuilding a lab run whose main machine is gone ends what is left of the old
// lab first: its other machines would hold their budget for nothing.
func TestLabRun_Rebuild_EndsTheOldLabFirst(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	old := f.labTerminals(t)
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", old["main"].SessionID).
		Update("state", terminalModels.StateDeleted).Error)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	w := postResume(resumeRouter(t, f.db, f.learner, ""), run.ID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	f.waitForTheBuild(t)

	assert.Contains(t, f.tt.deletedLabs, old["main"].LabRunID)
	var router terminalModels.Terminal
	require.NoError(t, f.db.First(&router, "session_id = ?", old["router"].SessionID).Error)
	assert.Equal(t, terminalModels.StateDeleted, router.State, "the old router no longer counts")
	assert.Len(t, f.tt.labBodies, 2, "a new lab is started")
}

// tt-backend's other refusals of a lab run, each answered as the learner can
// act on it, and none leaving a machine counted.
func TestLaunchLab_TTBackendRefusals(t *testing.T) {
	cases := map[string]struct {
		status   int
		body     string
		want     int
		saysWhat string
	}{
		"lab the network cannot run": {http.StatusBadRequest, `{"error":"machine router: no port eth9"}`, http.StatusUnprocessableEntity, "machine router: no port eth9"},
		"another 429":                {http.StatusTooManyRequests, `{"error":"rate_limited"}`, http.StatusInternalServerError, ""},
		"no host has room":           {http.StatusServiceUnavailable, `{"error":"no backend available"}`, http.StatusServiceUnavailable, "capacity"},
		"tt-backend fails":           {http.StatusInternalServerError, `oops`, http.StatusInternalServerError, ""},
		"an answer it cannot read":   {http.StatusOK, `not json`, http.StatusInternalServerError, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLabRunFixture(t, true)
			f.tt.labStatus, f.tt.labStatusBody = c.status, c.body

			w := f.launch(t)

			assert.Equal(t, c.want, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), c.saysWhat)
			var counting int64
			require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("user_id = ? AND state <> ?", f.learner, terminalModels.StateDeleted).Count(&counting).Error)
			assert.Zero(t, counting)
		})
	}
}

// A crash-traps lab hands its flags to every machine: any of them may be the
// one its setup reads them on.
func TestLabRun_CrashTraps_ConfigOnEveryMachine(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).
		Updates(map[string]any{"crash_traps": true, "flags_enabled": true}).Error)
	require.NoError(t, f.db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", f.lab.ID).Update("has_flag", true).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)

	for machine, terminal := range f.labTerminals(t) {
		assert.Contains(t, strings.Join(f.tt.scriptsOn(terminal.SessionID), "\n"), `"initial_password"`, "machine %s", machine)
	}
}

// A run whose terminal row is gone has no lab to draw, and that is no error.
func TestRunLabOf_TerminalRowGone_NoLab(t *testing.T) {
	db := freshTestDB(t)

	lab, err := services.RunLabOf(db, uuid.New(), "gone-terminal")

	assert.NoError(t, err)
	assert.Nil(t, lab)
}

// A cable is rewired only on a run whose machines are built and running, on a
// lab tt-backend still has.
func TestLabRun_Rewiring_OnlyOnARunningRunTtBackendStillHas(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("allow_rewiring", true).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	for _, status := range []string{"provisioning", "setup_failed"} {
		require.NoError(t, f.db.Model(&run).Update("status", status).Error)
		assert.Equal(t, http.StatusConflict, f.setPort(t, run.ID, f.learner, "router", "eth0", false).Code, status)
	}
	assert.Empty(t, f.tt.nics, "tt-backend is never asked while the run is not running")

	require.NoError(t, f.db.Model(&run).Update("status", "active").Error)
	f.tt.nicStatus = http.StatusNotFound
	assert.Equal(t, http.StatusNotFound, f.setPort(t, run.ID, f.learner, "router", "eth0", false).Code, "the lab is gone on tt-backend")
}

// A backend on Incus older than 6.21 cannot cut a cable the way a real one
// is cut: the learner gets a refusal the page can name, not a gateway error.
func TestLabRun_Rewiring_BackendTooOld_RefusedWithItsReason(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("allow_rewiring", true).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	f.tt.noRewiring = true

	w := f.setPort(t, run.ID, f.learner, "router", "eth0", false)

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"reason":"cable_cut_unsupported"`)
	assert.Contains(t, w.Body.String(), "6.21")
}

// A completed run keeps its machines, and the learner may go on experimenting
// with them: its cables still rewire. An abandoned run's do not.
func TestLabRun_Rewiring_AfterTheLabIsCompleted(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("allow_rewiring", true).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	require.NoError(t, f.db.Model(&run).Update("status", "completed").Error)
	w := f.setPort(t, run.ID, f.learner, "router", "eth0", false)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	require.NoError(t, f.db.Model(&run).Update("status", "abandoned").Error)
	assert.Equal(t, http.StatusConflict, f.setPort(t, run.ID, f.learner, "router", "eth0", true).Code)
	assert.Len(t, f.tt.nics, 1, "only the completed run's cut reaches tt-backend")
}

// A machine of the lab no image fits fails the launch as a lone session's
// machine does: no compatible environment.
func TestLaunchLab_AMachineNoImageFits_RefusedAsALoneSession(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.MachineTemplate{}).Where("name = ?", "router").Update("os_type", "nowhere").Error)

	w := f.launch(t)

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Empty(t, f.tt.labBodies)
}

// The class start of a lab run says why, with a reason the page can name.
func TestBulkStart_LabOfSeveralMachines_RefusedWithItsReason(t *testing.T) {
	f := newLabRunFixture(t, true)
	group := groupModels.ClassGroup{Name: "lab-class-http", DisplayName: "Lab class", OwnerUserID: f.learner}
	require.NoError(t, f.db.Omit("Metadata").Create(&group).Error)

	w := httptest.NewRecorder()
	setupBulkStartRouter(t, f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodPost,
		"/api/v1/teacher/groups/"+group.ID.String()+"/scenarios/"+f.lab.ID.String()+"/bulk-start", nil))

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"reason":"lab_run_bulk_start"`)
}

// tt-backend answering a lab without one of its machines: the run is not
// half-written, and the lab tt-backend made is deleted.
func TestLaunchLab_AnswerMissingAMachine_LabDeletedAndNothingCounts(t *testing.T) {
	f := newLabRunFixture(t, true)
	f.tt.labStatus, f.tt.labStatusBody = http.StatusOK, `{"lab_id":"lab-half","sessions":[{"id":"sess-main","name":"main","status":0}]}`

	w := f.launch(t)

	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Equal(t, []string{"lab-half"}, f.tt.deletedLabs)
	var counting int64
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("user_id = ? AND state <> ?", f.learner, terminalModels.StateDeleted).Count(&counting).Error)
	assert.Zero(t, counting)
}

// Stopping any machine of a lab run ends the whole lab: every machine's row,
// and the ports any of them published.
func TestLabRun_StopOneMachine_EndsTheLabAndItsExposedPorts(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	machines := f.labTerminals(t)
	router := machines["router"]
	require.NoError(t, f.db.Create(&terminalModels.ExposedPort{TerminalID: router.ID, SessionID: router.SessionID,
		UserID: f.learner, ContainerPort: 8080}).Error)

	require.NoError(t, terminalServices.NewTerminalTrainerService(f.db).StopSession(router.SessionID))

	assert.Equal(t, []string{router.LabRunID}, f.tt.deletedLabs)
	for machine, terminal := range f.labTerminals(t) {
		assert.Equal(t, terminalModels.StateDeleted, terminal.State, "machine %s", machine)
	}
	var ports int64
	require.NoError(t, f.db.Model(&terminalModels.ExposedPort{}).Where("session_id = ?", router.SessionID).Count(&ports).Error)
	assert.Zero(t, ports)
}

// Rewiring a run that is no lab run is refused: it has no cable to change.
func TestLabRun_Rewiring_LoneRunRefused(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("allow_rewiring", true).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("user_id = ?", f.learner).
		Updates(map[string]any{"lab_run_id": "", "lab_machine": ""}).Error)

	w := f.setPort(t, run.ID, f.learner, "router", "eth0", false)

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Empty(t, f.tt.nics)
}

// Every machine of a lab run is set up at once, the main one included: the
// main machine's setup is still running when the router's starts.
func TestLabRun_MainSetupRunsBesideTheOtherMachines(t *testing.T) {
	f := newLabRunFixture(t, true)
	routerStarted := make(chan struct{})
	var once sync.Once
	sawRouterDuringMain := false
	f.tt.onExec = func(script string) {
		switch {
		case strings.Contains(script, "router-setup"):
			once.Do(func() { close(routerStarted) })
		case strings.Contains(script, "main-setup"):
			select {
			case <-routerStarted:
				sawRouterDuringMain = true
			case <-time.After(2 * time.Second):
			}
		}
	}

	require.Equal(t, http.StatusOK, f.launch(t).Code)

	assert.True(t, sawRouterDuringMain, "the router's setup started while the main machine's ran")
}

// A completed lab run can still be ended: its machines stop, its result stays.
func TestLabRun_EndACompletedRun_StopsItsMachinesAndKeepsTheResult(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	require.NoError(t, f.db.Model(&run).Updates(map[string]any{"status": "completed", "grade": 100.0}).Error)
	labRunID := f.labTerminals(t)["main"].LabRunID

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", f.learner); c.Next() })
	router.POST("/api/v1/scenario-sessions/:id/abandon", scenarioController.NewScenarioProgressController(f.db).AbandonSession)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/scenario-sessions/"+run.ID.String()+"/abandon", nil))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{labRunID}, f.tt.deletedLabs)
	for machine, terminal := range f.labTerminals(t) {
		assert.Equal(t, terminalModels.StateDeleted, terminal.State, "machine %s", machine)
	}
	var stored models.ScenarioSession
	require.NoError(t, f.db.First(&stored, "id = ?", run.ID).Error)
	assert.Equal(t, "completed", stored.Status)
	require.NotNil(t, stored.Grade)
	assert.Equal(t, 100.0, *stored.Grade)
}

// Each machine's terminal records the template it was built from: the
// evidence of which machine the learner had.
func TestLabRun_EachMachineRecordsItsTemplate(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var machines []models.ScenarioMachine
	require.NoError(t, f.db.Where("scenario_id = ?", f.lab.ID).Find(&machines).Error)

	terminals := f.labTerminals(t)
	for _, machine := range machines {
		require.NotNil(t, terminals[machine.Name].MachineTemplateID, "machine %s", machine.Name)
		assert.Equal(t, machine.MachineTemplateID, *terminals[machine.Name].MachineTemplateID, "machine %s", machine.Name)
	}
}

// A learner reads a session's name: the lab's title, and the machine's for a
// lab of several, never an internal prefix.
func TestLabRun_SessionsAreNamedAfterTheLabAndTheirMachine(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)

	terminals := f.labTerminals(t)
	assert.Equal(t, "Lab run · main", terminals["main"].Name)
	assert.Equal(t, "Lab run · router", terminals["router"].Name)
}

// labCables are the cables of the learner's lab run as /info draws them.
func (f labRunFixture) labCables(t *testing.T, runID uuid.UUID) map[string]bool {
	t.Helper()
	w := httptest.NewRecorder()
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+runID.String()+"/info", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Lab struct {
			Cables []struct {
				Machine   string `json:"machine"`
				Port      string `json:"port"`
				Connected *bool  `json:"connected"`
			} `json:"cables"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	connected := map[string]bool{}
	for _, c := range info.Lab.Cables {
		if c.Connected == nil {
			continue
		}
		connected[c.Machine+"/"+c.Port] = *c.Connected
	}
	return connected
}

// A cable the learner unplugged is drawn unplugged after a reload, until it
// is plugged back.
func TestLabRun_Info_SaysWhichCablesAreConnected(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("allow_rewiring", true).Error)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	assert.Equal(t, map[string]bool{"main/eth0": true, "router/eth0": true}, f.labCables(t, run.ID))

	require.Equal(t, http.StatusOK, f.setPort(t, run.ID, f.learner, "router", "eth0", false).Code)
	assert.Equal(t, map[string]bool{"main/eth0": true, "router/eth0": false}, f.labCables(t, run.ID))

	require.Equal(t, http.StatusOK, f.setPort(t, run.ID, f.learner, "router", "eth0", true).Code)
	assert.Equal(t, map[string]bool{"main/eth0": true, "router/eth0": true}, f.labCables(t, run.ID))
}

// tt-backend unable to say which cables are connected: the lab is drawn
// without the state, never with a guessed one.
func TestLabRun_Info_TtBackendCannotTell_NoCableState(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	f.tt.labStateStatus = http.StatusServiceUnavailable

	assert.Empty(t, f.labCables(t, run.ID))
}

// labRewiringSupported is the run's rewiring_supported as /info gives it,
// nil when absent.
func (f labRunFixture) labRewiringSupported(t *testing.T, runID uuid.UUID) *bool {
	t.Helper()
	w := httptest.NewRecorder()
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+runID.String()+"/info", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Lab struct {
			RewiringSupported *bool `json:"rewiring_supported"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	return info.Lab.RewiringSupported
}

// The run page greys its cable buttons before the click on a backend too old
// to cut a cable; when tt-backend cannot tell, /info says nothing.
func TestLabRun_Info_SaysWhetherItsBackendCanRewire(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	assert.Equal(t, new(true), f.labRewiringSupported(t, run.ID))
	f.tt.noRewiring = true
	assert.Equal(t, new(false), f.labRewiringSupported(t, run.ID))
	f.tt.labStateStatus = http.StatusServiceUnavailable
	assert.Nil(t, f.labRewiringSupported(t, run.ID))
}

// A lab run refused for its budget says how many machines it needs, and how
// many of its largest size the learner's remaining budget still takes.
func TestLaunchLab_BudgetRefusal_SaysHowManyMachinesFit(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Updates(map[string]any{"max_cpu": 1000, "max_memory_mb": 600}).Error)

	w := f.launch(t)

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var body struct {
		Lab struct {
			Machines int    `json:"machines"`
			Fits     int    `json:"fits"`
			Size     string `json:"size"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, 2, body.Lab.Machines)
	assert.Equal(t, 1, body.Lab.Fits)
	assert.Equal(t, "S", body.Lab.Size)
}

// previewLab previews the lab as its author (an administrator here) would.
func (f labRunFixture) previewLab(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	setupPreviewRouterWithAdminStub(t, f.db, f.learner).ServeHTTP(w,
		httptest.NewRequest(http.MethodPost, "/api/v1/scenarios/"+f.lab.ID.String()+"/preview", nil))
	f.waitForTheBuild(t)
	return w
}

// A preview of a lab refused for its budget is answered as a launch is: the
// structured 403 that says how many machines fit.
func TestPreviewLab_BudgetRefusal_AnsweredAsALaunch(t *testing.T) {
	cases := map[string]func(f labRunFixture){
		"the plan's budget": func(f labRunFixture) {
			require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
				Updates(map[string]any{"max_cpu": 1000, "max_memory_mb": 600}).Error)
		},
		"tt-backend's key budget": func(f labRunFixture) {
			f.tt.labRefusals = 2 // refused, refreshed, refused again
			require.NoError(t, f.db.Model(&terminalModels.UserTerminalKey{}).Where("user_id = ?", f.learner).
				Update("terminal_trainer_key_id", 7).Error)
		},
	}
	for name, refuse := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLabRunFixture(t, true)
			refuse(f)

			w := f.previewLab(t)

			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			var body struct {
				Reason string `json:"reason"`
				Lab    *struct {
					Machines int    `json:"machines"`
					Size     string `json:"size"`
				} `json:"lab"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.Equal(t, "budget_exhausted", body.Reason)
			require.NotNil(t, body.Lab, w.Body.String())
			assert.Equal(t, 2, body.Lab.Machines)
			assert.Equal(t, "S", body.Lab.Size)
		})
	}
}

// The lab drawn on the run's page lists each machine's equipment: the
// distribution and size it was started with.
func TestLabRun_Info_ListsEachMachinesEquipment(t *testing.T) {
	f := newLabRunFixture(t, true)
	require.Equal(t, http.StatusOK, f.launch(t).Code)
	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)

	w := httptest.NewRecorder()
	setupTestRouterWithUser(f.db, f.learner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/"+run.ID.String()+"/info", nil))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var info struct {
		Lab struct {
			Machines []map[string]any `json:"machines"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	require.Len(t, info.Lab.Machines, 2)
	for _, machine := range info.Lab.Machines {
		assert.Equal(t, "debian", machine["distribution"], "machine %v", machine["name"])
		assert.Equal(t, "S", machine["size"], "machine %v", machine["name"])
		assert.EqualValues(t, 1, machine["vcpu"], "machine %v", machine["name"])
		assert.EqualValues(t, 512, machine["memory_mb"], "machine %v", machine["name"])
	}
}
