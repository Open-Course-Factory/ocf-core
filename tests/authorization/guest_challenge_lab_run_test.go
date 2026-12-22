package authorization_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/casdoor"
	configModels "soli/formations/src/configuration/models"
	scenarioModels "soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// A lab with a switch is a lab run (services.IsLabRun), which a browser cannot
// hold: a "by account" one goes to containers for a learner, and a guest, who
// has no container, is refused, as for a lab of several machines.
func TestStartChallenge_ByAccountLabWithASwitch_NotInTheBrowser(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	labID := seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineByAccount, time.Now().Add(-time.Hour))
	require.NoError(t, stack.db.Create(&scenarioModels.ScenarioSwitch{ScenarioID: labID, Name: "lan", Kind: scenarioModels.SwitchKindLab}).Error)

	assert.Equal(t, http.StatusConflict, startChallenge(t, stack, 1, "198.51.100.40").Code)
}

// A visitor's machine starts from its template's build too: it has no Debian
// mirror, so a prepared layer is its only way to a package.
func TestStartChallenge_TemplateWithAReadyBuild_TheGuestsMachineIsOfferedIt(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	t.Setenv("LABINUX_BUILDS_URL", "http://builds.example.org")
	t.Setenv("LABINUX_BUILDS_API_KEY", "key")
	t.Setenv("LABINUX_BUILDS_LAYERS_URL", "https://layers.example.org")
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	labID := seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	templateID, err := scenarioModels.MainMachineTemplateID(stack.db, labID)
	require.NoError(t, err)
	require.NoError(t, stack.db.Model(&scenarioModels.MachineTemplate{}).Where("id = ?", templateID).
		Updates(map[string]any{"setup_script": "apt-get install -y tree", "prebuild": true, "is_public": true, "browser_ready": true}).Error)
	require.NoError(t, scenarioModels.RefreshRecipeHash(stack.db, templateID))
	var template scenarioModels.MachineTemplate
	require.NoError(t, stack.db.First(&template, "id = ?", templateID).Error)
	require.NoError(t, stack.db.AutoMigrate(&scenarioModels.TemplateBuild{}))
	require.NoError(t, scenarioModels.RecordTemplateLayer(stack.db, template.RecipeHash, "browser/stack", scenarioModels.TemplateBuildReady, "",
		scenarioModels.TemplateLayer{File: "stack/a.erofs", Size: 1}))

	w := startChallenge(t, stack, 1, "198.51.100.42")

	require.Less(t, w.Code, 300, w.Body.String())
	var terminal terminalModels.Terminal
	require.NoError(t, stack.db.Where("user_id LIKE ?", "guest%").First(&terminal).Error)
	assert.Equal(t, template.RecipeHash, terminal.TemplateBuild)
}

// seedGuestLabChallenge publishes challenge number on a lab run in the
// browser: its main machine and a router on one switch, cables not to be cut.
func seedGuestLabChallenge(t *testing.T, db *gorm.DB, number int) uuid.UUID {
	t.Helper()
	for _, key := range []string{terminalServices.MachineTemplatesFeatureKey, terminalServices.MultiMachineLabsFeatureKey} {
		require.NoError(t, db.Unscoped().Where("key = ?", key).Delete(&configModels.Feature{}).Error)
		require.NoError(t, db.Create(&configModels.Feature{Key: key, Name: key, Enabled: true}).Error)
	}
	labID := seedChallenge(t, db, number, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	var lab scenarioModels.Scenario
	require.NoError(t, db.Preload("Machines").First(&lab, "id = ?", labID).Error)
	router := scenarioModels.MachineTemplate{Name: "router-" + uuid.NewString()[:8], InstanceType: "s", OsType: "deb", IsPublic: true}
	require.NoError(t, db.Create(&router).Error)
	routerMachine := scenarioModels.ScenarioMachine{ScenarioID: labID, Name: "router", Order: 1, MachineTemplateID: router.ID}
	require.NoError(t, db.Create(&routerMachine).Error)
	lan := scenarioModels.ScenarioSwitch{ScenarioID: labID, Name: "lan", Kind: scenarioModels.SwitchKindLab}
	require.NoError(t, db.Create(&lan).Error)
	for _, machineID := range []uuid.UUID{lab.MainMachine().ID, routerMachine.ID} {
		require.NoError(t, db.Create(&scenarioModels.ScenarioCable{ScenarioID: labID, MachineID: machineID, Port: "eth0", SwitchID: lan.ID}).Error)
	}
	return labID
}

// A challenge from #7 on is a lab run in the visitor's browser: every
// machine gets its terminal, linked as one lab run, and each counts against
// the guests' cap.
func TestStartChallenge_GuestLabRun_EveryMachineStartsInOneLabRun(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	seedGuestLabChallenge(t, stack.db, 7)

	w := startChallenge(t, stack, 7, "198.51.100.70")

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var started struct {
		SessionID string `json:"session_id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &started))
	var run scenarioModels.ScenarioSession
	require.NoError(t, stack.db.First(&run, "id = ?", started.SessionID).Error)
	var terminals []terminalModels.Terminal
	require.NoError(t, stack.db.Where("user_id = ?", run.UserID).Order("lab_machine").Find(&terminals).Error)
	require.Len(t, terminals, 2)
	assert.NotEmpty(t, terminals[0].LabRunID)
	assert.Equal(t, terminals[0].LabRunID, terminals[1].LabRunID)
	assert.Equal(t, "router", terminals[1].LabMachine)
	assert.Equal(t, []terminalModels.LabPort{{Port: "eth0", Switch: "lan", Connected: true}}, terminals[1].LabPorts)
	assert.True(t, terminalModels.IsLocalSessionID(terminals[1].SessionID))
	assert.Contains(t, []string{terminals[0].SessionID, terminals[1].SessionID}, *run.TerminalSessionID)
	live, err := terminalServices.CountLiveGuestMachines(stack.db)
	require.NoError(t, err)
	assert.Equal(t, 2, live)
}

// A lab run takes all its machines or none: with fewer free guest machines
// than it has, the platform is full and nothing of the run is kept.
func TestStartChallenge_GuestLabRunWithFewerFreeMachinesThanItHas_FullAndNothingStarted(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, `{"cap":2,"per_ip_per_10min":100}`)
	seedGuestLabChallenge(t, stack.db, 7)
	require.NoError(t, stack.db.Create(&terminalModels.Terminal{
		SessionID: terminalModels.LocalSessionIDPrefix + uuid.NewString(), UserID: casdoor.GuestUserIDPrefix + "busy",
		State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Minute), UserTerminalKeyID: uuid.New(),
	}).Error)

	w := startChallenge(t, stack, 7, "198.51.100.71")

	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.JSONEq(t, `{"state":"full","retry_after":60}`, w.Body.String())
	live, err := terminalServices.CountLiveGuestMachines(stack.db)
	require.NoError(t, err)
	assert.Equal(t, 1, live, "no machine of the refused run")
	var keys int64
	require.NoError(t, stack.db.Model(&terminalModels.UserTerminalKey{}).Where("user_id LIKE ?", casdoor.GuestUserIDPrefix+"%").Count(&keys).Error)
	assert.Zero(t, keys)

	openGuestChallenges(t, stack.db, true, `{"cap":3,"per_ip_per_10min":100}`)
	assert.Equal(t, http.StatusCreated, startChallenge(t, stack, 7, "198.51.100.72").Code, "two free machines hold it")
}

// The guest's token names the run, and every route of GuestRoutes is the
// run's: it reaches each machine of the lab through them (one agent runs
// them all, the info describes them all), and nothing else: not the cables
// (a challenge's are not cut), nor a route that finds the run by a machine.
func TestGuestToken_GuestLabRun_ReachesEveryMachineThroughTheRunOnly(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	seedGuestLabChallenge(t, stack.db, 7)
	w := startChallenge(t, stack, 7, "198.51.100.73")
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var started struct {
		SessionID string `json:"session_id"`
		Token     string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &started))
	var router terminalModels.Terminal
	require.NoError(t, stack.db.First(&router, "lab_machine = ?", "router").Error)

	code, body := stack.do(t, started.Token, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + started.SessionID + "/info"})
	require.Equal(t, http.StatusOK, code, body)
	var info struct {
		Lab struct {
			Machines []struct {
				Name string `json:"name"`
			} `json:"machines"`
		} `json:"lab"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &info))
	require.Len(t, info.Lab.Machines, 2)
	assert.Equal(t, "router", info.Lab.Machines[1].Name)

	for _, req := range []matrixRequest{
		{method: http.MethodPost, path: "/api/v1/scenario-sessions/" + started.SessionID + "/machines/router/ports/eth0", body: map[string]any{"connected": false}},
		{method: http.MethodPost, path: "/api/v1/scenario-sessions/" + started.SessionID + "/skip-to-step", body: map[string]any{"step_order": 0}},
		{method: http.MethodGet, path: "/api/v1/scenario-sessions/by-terminal/" + router.SessionID},
	} {
		code, body := stack.do(t, started.Token, req)
		assert.Truef(t, refused(code), "%s %s: %d %s", req.method, req.path, code, body)
	}
}

// The challenge's page says, before the start, how many machines each level
// runs in the visitor's browser and how much memory they take together, so a
// computer too small is told before it takes guest machines.
func TestGetChallenge_EachLevelSaysItsMachinesAndTheirMemory(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	labID := seedGuestLabChallenge(t, stack.db, 7)
	seedChallenge(t, stack.db, 8, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	var lab scenarioModels.Scenario
	require.NoError(t, scenarioServices.LabTopologyPreload(stack.db).First(&lab, "id = ?", labID).Error)

	levelOf := func(number int) map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/public/challenges/"+strconv.Itoa(number), nil)
		rec := httptest.NewRecorder()
		stack.router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			Levels []map[string]any `json:"levels"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.Len(t, out.Levels, 1)
		return out.Levels[0]
	}

	labRun := levelOf(7)
	assert.Equal(t, float64(2), labRun["machine_count"])
	assert.Equal(t, float64(scenarioServices.LocalRunMemoryMiB(lab)), labRun["memory_mib"])
	assert.GreaterOrEqual(t, labRun["memory_mib"], float64(2048), "two machines of at least 1 GiB each")
	lone := levelOf(8)
	assert.Equal(t, float64(1), lone["machine_count"])
	assert.GreaterOrEqual(t, lone["memory_mib"], float64(1024))
}

// A guest who gives up frees every machine of the lab run, not its main one
// alone: the cap counts them all.
func TestAbandonChallenge_GuestLabRun_FreesEveryMachine(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	seedGuestLabChallenge(t, stack.db, 7)
	w := startChallenge(t, stack, 7, "198.51.100.74")
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var started struct {
		SessionID string `json:"session_id"`
		Token     string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &started))

	code, body := stack.do(t, started.Token, matrixRequest{method: http.MethodPost, path: "/api/v1/scenario-sessions/" + started.SessionID + "/abandon"})

	require.Equal(t, http.StatusOK, code, body)
	assert.Eventually(t, func() bool {
		live, err := terminalServices.CountLiveGuestMachines(stack.db)
		return err == nil && live == 0
	}, 2*time.Second, 20*time.Millisecond)
}
