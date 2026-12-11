package scenarios_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"

	"gorm.io/gorm"
)

func setupTestRouter(db *gorm.DB) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	// Set userId and roles directly to bypass auth middleware in tests
	api.Use(func(c *gin.Context) {
		c.Set("userId", "test-user-123")
		c.Set("userRoles", []string{"admin"})
		c.Next()
	})

	controller := scenarioController.NewScenarioController(db)
	launchController := scenarioController.NewScenarioLaunchController(db)
	progressController := scenarioController.NewScenarioProgressController(db)

	// Scenario management routes
	scenarios := api.Group("/scenarios")
	scenarios.POST("/import", controller.ImportScenario)
	scenarios.POST("/seed", controller.SeedScenario)

	// Session routes
	sessions := api.Group("/scenario-sessions")
	sessions.POST("/launch", launchController.LaunchScenario)
	sessions.GET("/by-terminal/:terminalId", controller.GetSessionByTerminal)
	sessions.GET("/:id/info", controller.GetSessionInfo)
	sessions.GET("/:id/current-step", progressController.GetCurrentStep)
	sessions.POST("/:id/verify", progressController.VerifyStep)
	sessions.POST("/:id/submit-flag", progressController.SubmitFlag)
	sessions.POST("/:id/abandon", progressController.AbandonSession)

	return r
}

// --- LaunchScenario input tests ---
//
// Both outcomes are decided before any terminal is provisioned, so no
// tt-backend stand-in is needed.

func TestLaunchScenario_InvalidID(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	w := postLaunch(router, "not-a-uuid")

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestLaunchScenario_NotFound(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	w := postLaunch(router, uuid.New().String())

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// postLaunch posts POST /scenario-sessions/launch for scenarioID and returns
// the recorded response.
func postLaunch(router *gin.Engine, scenarioID string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"scenario_id": scenarioID})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenario-sessions/launch", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	return w
}

// --- GetCurrentStep tests ---

func TestGetCurrentStep_Success(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	scenario := models.Scenario{
		Name:        "get-step-ctrl",
		Title:       "Get Step Controller",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{
		ScenarioID:  scenario.ID,
		Order:       0,
		Title:       "First Step",
		TextContent: "Do this",
		HintContent: "Hint here",
		HasFlag:     true,
	}
	require.NoError(t, db.Create(&step).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "test-user-123",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	progress := models.ScenarioStepProgress{
		SessionID: session.ID,
		StepOrder: 0,
		Status:    "active",
	}
	require.NoError(t, db.Create(&progress).Error)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/"+session.ID.String()+"/current-step", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, "First Step", response["title"])
	assert.Equal(t, "Do this", response["text"])
	assert.Equal(t, "active", response["status"])
	assert.Equal(t, true, response["has_flag"])
}

func TestGetCurrentStep_InvalidID(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/bad-uuid/current-step", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// --- VerifyStep tests ---

func TestVerifyStep_NoTerminal(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	scenario := models.Scenario{
		Name:        "verify-no-term",
		Title:       "Verify No Terminal",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{
		ScenarioID:   scenario.ID,
		Order:        0,
		Title:        "Step 1",
		VerifyScript: "#!/bin/bash\ntrue",
	}
	require.NoError(t, db.Create(&step).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "test-user-123",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
		// No TerminalSessionID
	}
	require.NoError(t, db.Create(&session).Error)

	sp := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 0, Status: "active"}
	require.NoError(t, db.Create(&sp).Error)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenario-sessions/"+session.ID.String()+"/verify", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// --- SubmitFlag tests ---

func TestSubmitFlag_Success(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	scenario := models.Scenario{
		Name:         "flag-ctrl-test",
		Title:        "Flag Controller Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{
		ScenarioID: scenario.ID,
		Order:      0,
		Title:      "Step 1",
		HasFlag:    true,
	}
	require.NoError(t, db.Create(&step).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "test-user-123",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	flag := models.ScenarioFlag{
		SessionID:    session.ID,
		StepOrder:    0,
		ExpectedFlag: "FLAG{abcdef1234567890}",
	}
	require.NoError(t, db.Create(&flag).Error)

	body, _ := json.Marshal(map[string]string{"flag": "FLAG{abcdef1234567890}"})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenario-sessions/"+session.ID.String()+"/submit-flag", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, true, response["correct"])
}

func TestSubmitFlag_MissingBody(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	session := models.ScenarioSession{
		ScenarioID:  uuid.New(),
		UserID:      "test-user-123",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	// We just need any session ID for the URL; the body validation should fail first
	require.NoError(t, db.Create(&session).Error)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenario-sessions/"+session.ID.String()+"/submit-flag", nil)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSubmitFlag_ExceedsMaxLength_ReturnsValidationError(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	session := models.ScenarioSession{
		ScenarioID:  uuid.New(),
		UserID:      "test-user-123",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	// Create a flag string that exceeds 1000 characters
	longFlag := make([]byte, 1001)
	for i := range longFlag {
		longFlag[i] = 'A'
	}
	body, _ := json.Marshal(map[string]string{"flag": string(longFlag)})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenario-sessions/"+session.ID.String()+"/submit-flag", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// --- AbandonSession tests ---

func TestAbandonSession_Success(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	scenario := models.Scenario{
		Name:        "abandon-ctrl",
		Title:       "Abandon Controller",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "test-user-123",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenario-sessions/"+session.ID.String()+"/abandon", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	// Verify session is abandoned in DB
	var updated models.ScenarioSession
	db.First(&updated, "id = ?", session.ID)
	assert.Equal(t, "abandoned", updated.Status)
}

func TestAbandonSession_NotFound(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	fakeID := uuid.New()
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenario-sessions/"+fakeID.String()+"/abandon", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// --- ImportScenario tests ---

func TestImportScenario_NotImplemented(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	body, _ := json.Marshal(map[string]string{
		"git_repository": "https://example.com/repo.git",
	})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenarios/import", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotImplemented, w.Code)
}

// --- GetSessionByTerminal tests ---

func TestGetSessionByTerminal_Success(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	scenario := models.Scenario{
		Name:        "terminal-lookup",
		Title:       "Terminal Lookup Test",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	terminalID := "terminal-lookup-abc"
	session := models.ScenarioSession{
		ScenarioID:        scenario.ID,
		UserID:            "test-user-123",
		TerminalSessionID: &terminalID,
		CurrentStep:       0,
		Status:            "active",
		StartedAt:         time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.NotEmpty(t, response["id"])
	assert.Equal(t, terminalID, response["terminal_session_id"])
	assert.Equal(t, "active", response["status"])
}

// A machine in the learner's browser opens its console itself: it reads the
// uid the console runs as here, as tt-backend gets it for a container.
func TestGetSessionByTerminal_SaysWhichUserTheConsoleRunsAs(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)
	uid := 1000
	for name, sessionUser := range map[string]*int{"a learner uid": &uid, "root": nil} {
		t.Run(name, func(t *testing.T) {
			scenario := models.Scenario{Name: "console-user-" + uuid.NewString(), Title: "Console User", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian", SessionUser: sessionUser}),
				CreatedByID: "creator-1"}
			require.NoError(t, db.Create(&scenario).Error)
			terminalID := "local-" + uuid.NewString()
			require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: scenario.ID, UserID: "test-user-123",
				TerminalSessionID: &terminalID, Status: "active", StartedAt: time.Now()}).Error)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)

			var response map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			if sessionUser == nil {
				assert.NotContains(t, response, "session_user", "no uid: the console runs as root")
			} else {
				assert.EqualValues(t, 1000, response["session_user"])
			}
		})
	}
}

// A desktop scenario lists the apps it offers in unkernel's launcher,
// which the learner's tab reads with the run.
func TestGetSessionByTerminal_GivesTheAppsTheMachineOffers(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)
	for name, machineApps := range map[string]string{"some apps": `["python","nvim"]`, "none": ""} {
		t.Run(name, func(t *testing.T) {
			scenario := models.Scenario{Name: "machine-apps-" + uuid.NewString(), Title: "Machine Apps", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian", MachineApps: machineApps}),
				CreatedByID: "creator-1", Machine: models.ScenarioMachineLocal}
			require.NoError(t, db.Create(&scenario).Error)
			terminalID := "local-" + uuid.NewString()
			require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: scenario.ID, UserID: "test-user-123",
				TerminalSessionID: &terminalID, Status: "active", StartedAt: time.Now()}).Error)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)

			var response map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			if machineApps == "" {
				assert.NotContains(t, response, "machine_apps", "no apps: the console")
			} else {
				assert.Equal(t, []any{"python", "nvim"}, response["machine_apps"])
			}
		})
	}
}

// The scenario, not its apps, says whether the learner's tab shows a terminal
// or unkernel's desktop: apps on a terminal scenario are ignored.
func TestGetSessionByTerminal_GivesTheMachineDisplay(t *testing.T) {
	db := freshTestDB(t)
	setDesktopSwitches(t, db, true, true)
	router := setupTestRouter(db)
	for _, display := range []string{models.ScenarioMachineDisplayTerminal, models.ScenarioMachineDisplayDesktop} {
		t.Run(display, func(t *testing.T) {
			scenario := models.Scenario{Name: "machine-display-" + uuid.NewString(), Title: "Machine Display", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian", MachineApps: `["nvim"]`, MachineDisplay: display}),
				CreatedByID: "creator-1", Machine: models.ScenarioMachineLocal}
			require.NoError(t, db.Create(&scenario).Error)
			terminalID := "local-" + uuid.NewString()
			require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: scenario.ID, UserID: "test-user-123",
				TerminalSessionID: &terminalID, Status: "active", Machine: models.ScenarioMachineLocal, StartedAt: time.Now()}).Error)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)

			var response map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, display, response["machine_display"])
		})
	}
}

// A machine in the learner's browser gets the memory of the size the scenario
// asks for, from the size catalog: at least 1 GiB (smaller sizes cannot run a
// Debian lab); without a size the catalog knows, LocalProvisioning's default, S.
func TestGetSessionByTerminal_GivesTheMachineMemoryOfTheScenarioSize(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)
	for size, want := range map[string]float64{"xs": 1024, "s": 1024, "M": 1024, "l": 2048, "xl": 4096, "": 1024, "debian": 1024} {
		t.Run("size "+size, func(t *testing.T) {
			scenario := models.Scenario{Name: "machine-memory-" + uuid.NewString(), Title: "Machine Memory", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: size}),
				CreatedByID: "creator-1", Machine: models.ScenarioMachineLocal}
			require.NoError(t, db.Create(&scenario).Error)
			terminalID := "local-" + uuid.NewString()
			require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: scenario.ID, UserID: "test-user-123",
				TerminalSessionID: &terminalID, Status: "active", StartedAt: time.Now()}).Error)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)

			var response map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, want, response["machine_memory_mib"])
		})
	}
}

// A machine in the learner's browser gets the vCPUs of the size the scenario
// asks for, rounded up to whole CPUs (xs is half a vCPU, which still needs
// one); without a size the catalog knows, LocalProvisioning's default, S.
func TestGetSessionByTerminal_GivesTheMachineCPUsOfTheScenarioSize(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)
	for size, want := range map[string]float64{"xs": 1, "s": 1, "M": 2, "l": 4, "": 1, "debian": 1} {
		t.Run("size "+size, func(t *testing.T) {
			scenario := models.Scenario{Name: "machine-cpus-" + uuid.NewString(), Title: "Machine CPUs", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: size}),
				CreatedByID: "creator-1", Machine: models.ScenarioMachineLocal}
			require.NoError(t, db.Create(&scenario).Error)
			terminalID := "local-" + uuid.NewString()
			require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: scenario.ID, UserID: "test-user-123",
				TerminalSessionID: &terminalID, Status: "active", StartedAt: time.Now()}).Error)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)

			var response map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, want, response["machine_cpus"])
		})
	}
}

// A run's machine in the browser boots with the platform's defaults, each key
// the scenario sets replacing the platform's, except the kernel command line,
// which only the platform sets: a row that carries one anyway (written before
// the rule, or by hand) does not reach the learner.
func TestGetSessionByTerminal_GivesTheMachineBootOfThePlatformUnderTheScenario(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)
	require.NoError(t, services.SaveLocalMachineBootDefaults(db, mustParseBoot(t, `{"jit":false,"append":"quiet"}`)))
	for overrides, want := range map[string]map[string]any{
		"":                                {"jit": false, "verbose": false, "display": true, "sound": true, "append": "quiet", "console_hidden": false},
		`{"sound":false}`:                 {"jit": false, "verbose": false, "display": true, "sound": false, "append": "quiet", "console_hidden": false},
		`{"jit":true,"append":"init=/x"}`: {"jit": true, "verbose": false, "display": true, "sound": true, "append": "quiet", "console_hidden": false},
	} {
		t.Run("overrides "+overrides, func(t *testing.T) {
			scenario := models.Scenario{Name: "machine-boot-" + uuid.NewString(), Title: "Machine Boot", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s", MachineBoot: overrides}),
				CreatedByID: "creator-1", Machine: models.ScenarioMachineLocal}
			require.NoError(t, db.Create(&scenario).Error)
			terminalID := "local-" + uuid.NewString()
			require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: scenario.ID, UserID: "test-user-123",
				TerminalSessionID: &terminalID, Status: "active", StartedAt: time.Now()}).Error)

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)

			var response map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, want, response["machine_boot"])
		})
	}
}

func mustParseBoot(t *testing.T, raw string) models.LocalMachineBoot {
	t.Helper()
	boot, err := models.ParseLocalMachineBoot(raw)
	require.NoError(t, err)
	return boot
}

func TestGetSessionByTerminal_NotFound(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/unknown-terminal", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// --- SeedScenario tests ---

func TestSeedScenario_Success(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	payload := map[string]any{
		"title":          "My Seed Scenario",
		"description":    "A test scenario created via seed",
		"difficulty":     "beginner",
		"estimated_time_minutes": 15,
		"instance_type":  "ubuntu:22.04",
		"flags_enabled":  true,
		"crash_traps":    true,
		"intro_text":     "# Welcome",
		"finish_text":    "# Done",
		"steps": []map[string]any{
			{
				"title":            "Step 1",
				"text_content":     "Do something",
				"hint_content":     "Try this",
				"verify_script":    "#!/bin/bash\ntrue",
				"background_script": "",
				"foreground_script": "",
				"has_flag":         true,
			},
			{
				"title":        "Step 2",
				"text_content": "Do another thing",
				"verify_script": "#!/bin/bash\ntest -f /tmp/file",
				"has_flag":     false,
			},
		},
	}

	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenarios/seed", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusCreated, w.Code)

	var response map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, "My Seed Scenario", response["title"])
	assert.Equal(t, "my-seed-scenario", response["name"])
	assert.Equal(t, "seed", response["source_type"])
	assert.Equal(t, "beginner", response["difficulty"])
	assert.Equal(t, "ubuntu:22.04", response["instance_type"])
	assert.Equal(t, true, response["flags_enabled"])
	assert.Equal(t, true, response["crash_traps"])
	assert.Equal(t, "# Welcome", response["intro_text"])
	assert.Equal(t, "# Done", response["finish_text"])

	// Verify steps
	stepsRaw, ok := response["steps"].([]any)
	require.True(t, ok)
	assert.Len(t, stepsRaw, 2)

	step0 := stepsRaw[0].(map[string]any)
	assert.Equal(t, "Step 1", step0["title"])
	assert.Equal(t, "Do something", step0["text_content"])
	assert.Equal(t, float64(0), step0["order"])
	assert.Equal(t, true, step0["has_flag"])

	step1 := stepsRaw[1].(map[string]any)
	assert.Equal(t, "Step 2", step1["title"])
	assert.Equal(t, float64(1), step1["order"])
	assert.Equal(t, false, step1["has_flag"])

	// Verify persisted in DB
	var count int64
	db.Model(&models.Scenario{}).Count(&count)
	assert.Equal(t, int64(1), count)

	var stepCount int64
	db.Model(&models.ScenarioStep{}).Count(&stepCount)
	assert.Equal(t, int64(2), stepCount)
}

func TestSeedScenario_MissingTitle(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	payload := map[string]any{
		"steps": []map[string]any{
			{"title": "Step 1", "text_content": "Do something"},
		},
	}

	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenarios/seed", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// setupTestRouterWithUser creates a test router with a custom userId
func setupTestRouterWithUser(db *gorm.DB, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Next()
	})

	controller := scenarioController.NewScenarioController(db)

	sessions := api.Group("/scenario-sessions")
	sessions.GET("/by-terminal/:terminalId", controller.GetSessionByTerminal)
	sessions.GET("/:id/info", controller.GetSessionInfo)

	return r
}

// --- IDOR tests ---

func TestGetSessionByTerminal_IDOR_Returns403(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "idor-test",
		Title:       "IDOR Test",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	terminalID := "term-123"
	session := models.ScenarioSession{
		ScenarioID:        scenario.ID,
		UserID:            "user-A",
		TerminalSessionID: &terminalID,
		CurrentStep:       0,
		Status:            "active",
		StartedAt:         time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	// Create router with user-B (different from session owner user-A)
	router := setupTestRouterWithUser(db, "user-B")

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestGetSessionByTerminal_OtherUsersSession_Denied is the #409 regression guard
// for GET /scenario-sessions/by-terminal/:terminalId. This route is Layer-2
// SelfScoped (NOT middleware-enforced) — the ONLY ownership check is the handler's
// `session.UserID != userID` guard (scenarioController.go:120-127). It is safe
// today; this test locks that so a future refactor cannot silently drop the check.
//
// It complements TestGetSessionByTerminal_IDOR_Returns403 (which only asserts the
// 403 status) by also asserting the 403 body does not DISCLOSE the non-owner
// session's identity — a status-only assertion would still pass if the handler
// started leaking the row before denying.
func TestGetSessionByTerminal_OtherUsersSession_Denied(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "by-terminal-selfscope",
		Title:       "By-terminal self-scope guard",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	terminalID := "term-owned-by-B"
	sessionB := models.ScenarioSession{
		ScenarioID:        scenario.ID,
		UserID:            "user-B",
		TerminalSessionID: &terminalID,
		CurrentStep:       0,
		Status:            "active",
		StartedAt:         time.Now(),
	}
	require.NoError(t, db.Create(&sessionB).Error)

	// Drive the REAL handler as user-A against user-B's terminal.
	router := setupTestRouterWithUser(db, "user-A")

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/by-terminal/"+terminalID, nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code,
		"A must be denied B's session by terminal; body=%s", w.Body.String())
	// The denial must not leak B's session identity or ownership.
	assert.NotContains(t, w.Body.String(), sessionB.ID.String(),
		"403 body must not disclose the non-owner session id")
	assert.NotContains(t, w.Body.String(), "user-B",
		"403 body must not disclose the non-owner session's UserID")
}

// setupMySessionsRouter mounts the REAL GetMySessions handler behind a middleware
// that stamps the acting user, so the handler's service-level owner scoping
// (ScenarioSessionService.GetMySessions → WHERE user_id = ?, scenarioSessionService.go:1004)
// is exercised end-to-end.
func setupMySessionsRouter(db *gorm.DB, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Next()
	})

	launchController := scenarioController.NewScenarioLaunchController(db)

	sessions := api.Group("/scenario-sessions")
	sessions.GET("/my", launchController.GetMySessions)

	return r
}

// TestGetMySessions_ReturnsOnlyCallersSessions is the #409 regression guard for
// GET /scenario-sessions/my. This route is Layer-2 SelfScoped (NOT
// middleware-enforced) — owner scoping lives ENTIRELY in the service query
// `WHERE user_id = ?`. It is correct today; this test locks it so a future
// refactor cannot silently return other users' sessions. Assertion is on the
// observable response body (the returned session ids), not a mock call.
func TestGetMySessions_ReturnsOnlyCallersSessions(t *testing.T) {
	db := freshTestDB(t)

	// Two distinct scenarios so both sessions can be active without tripping the
	// (user_id, scenario_id) active-session uniqueness assumptions.
	scenarioA := models.Scenario{Name: "my-sessions-A", Title: "A", CreatedByID: "creator-1"}
	scenarioB := models.Scenario{Name: "my-sessions-B", Title: "B", CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&scenarioA).Error)
	require.NoError(t, db.Create(&scenarioB).Error)

	sessionA := models.ScenarioSession{
		ScenarioID: scenarioA.ID,
		UserID:     "user-A",
		Status:     "active",
		StartedAt:  time.Now(),
	}
	sessionB := models.ScenarioSession{
		ScenarioID: scenarioB.ID,
		UserID:     "user-B",
		Status:     "active",
		StartedAt:  time.Now(),
	}
	require.NoError(t, db.Create(&sessionA).Error)
	require.NoError(t, db.Create(&sessionB).Error)

	// Drive the REAL handler as user-A.
	router := setupMySessionsRouter(db, "user-A")

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/my", nil)
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "GetMySessions should succeed; body=%s", w.Body.String())

	var sessions []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sessions))

	ids := map[string]bool{}
	for _, s := range sessions {
		if id, ok := s["id"].(string); ok {
			ids[id] = true
		}
	}
	assert.True(t, ids[sessionA.ID.String()], "A must see own session")
	assert.False(t, ids[sessionB.ID.String()], "A must NOT see B's session (cross-user read)")
	assert.Len(t, sessions, 1, "GetMySessions must return only the caller's sessions")
}

// TestGetMySessions_ReportsIsPreview lets the scenario editor tell an author's
// preview from their own learner run of the same scenario: only a preview
// accepts POST /scenario-sessions/:id/test-verify.
func TestGetMySessions_ReportsIsPreview(t *testing.T) {
	db := freshTestDB(t)

	scenarioA := models.Scenario{Name: "my-sessions-preview-A", Title: "A", CreatedByID: "author-1"}
	scenarioB := models.Scenario{Name: "my-sessions-preview-B", Title: "B", CreatedByID: "author-1"}
	require.NoError(t, db.Create(&scenarioA).Error)
	require.NoError(t, db.Create(&scenarioB).Error)
	preview := models.ScenarioSession{ScenarioID: scenarioA.ID, UserID: "author-1", Status: "active", StartedAt: time.Now(), IsPreview: true}
	run := models.ScenarioSession{ScenarioID: scenarioB.ID, UserID: "author-1", Status: "active", StartedAt: time.Now()}
	require.NoError(t, db.Create(&preview).Error)
	require.NoError(t, db.Create(&run).Error)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/my", nil)
	setupMySessionsRouter(db, "author-1").ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var sessions []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sessions))
	isPreview := map[string]any{}
	for _, s := range sessions {
		isPreview[s["id"].(string)] = s["is_preview"]
	}
	assert.Equal(t, true, isPreview[preview.ID.String()])
	assert.Equal(t, false, isPreview[run.ID.String()], "is_preview must be present and false on a learner run")
}

// myRun returns the fixture's run as GET /scenario-sessions/my reports it.
func myRun(t *testing.T, f resumeFixture) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/my", nil)
	setupMySessionsRouter(f.db, f.learnerID).ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	var sessions []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sessions))
	for _, s := range sessions {
		if s["id"] == f.run.ID.String() {
			return s
		}
	}
	t.Fatalf("the run is not in my sessions: %s", w.Body.String())
	return nil
}

// "Start over" relaunches from this list. It must relaunch where the run
// lives — the organization its terminal was filed under, whose trainers
// supervise it and whose plan pays for it — not wherever the user's best plan
// happens to be.
func TestGetMySessions_ReportsTheRunsTerminalOrganization(t *testing.T) {
	f := seedResumableRun(t, "my-sessions-terminal-org", resumeSeed{inOrg: true})
	filedUnder := createTestOrg(t, f.db, "other-org-owner")
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.oldTerminal).
		Update("organization_id", filedUnder).Error)

	assert.Equal(t, filedUnder.String(), myRun(t, f)["organization_id"],
		"the run's terminal says which organization the run belongs to")
}

// A terminal filed under no organization leaves the scenario's own: a
// scenario never leaves its org.
func TestGetMySessions_OrganizationFallsBackToTheScenarios(t *testing.T) {
	f := seedResumableRun(t, "my-sessions-scenario-org", resumeSeed{inOrg: true})
	require.NoError(t, f.db.Model(&terminalModels.Terminal{}).Where("session_id = ?", f.oldTerminal).
		Update("organization_id", nil).Error)

	assert.Equal(t, f.orgID.String(), myRun(t, f)["organization_id"])
}

// "Start over" rebuilds the world in the language the run was played in.
func TestGetMySessions_ReportsTheRunsLocale(t *testing.T) {
	f := seedResumableRun(t, "my-sessions-locale", resumeSeed{})
	require.NoError(t, f.db.Model(&models.ScenarioSession{}).Where("id = ?", f.run.ID).
		Update("locale", "fr").Error)

	assert.Equal(t, "fr", myRun(t, f)["locale"])
}

// A run started before locales existed — or in the scenario's own language —
// has none to report.
func TestGetMySessions_RunWithoutLocale_OmitsIt(t *testing.T) {
	f := seedResumableRun(t, "my-sessions-no-locale", resumeSeed{})

	run := myRun(t, f)
	assert.NotContains(t, run, "locale")
	assert.NotContains(t, run, "organization_id", "a public scenario on a personal terminal belongs to no organization")
}

func TestSeedScenario_WithOsType(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	payload := map[string]any{
		"title":         "OsType Test Scenario",
		"instance_type": "ubuntu:22.04",
		"os_type":       "deb",
		"steps": []map[string]any{
			{"title": "Step 1", "text_content": "Do something"},
		},
	}

	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenarios/seed", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusCreated, w.Code)

	var response map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, "deb", response["os_type"])

	// Verify persisted in DB
	var scenario models.Scenario
	db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").First(&scenario, "name = ?", "ostype-test-scenario")
	assert.Equal(t, "deb", scenario.MainTemplate().OsType)
}

func TestSeedScenario_NoSteps(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	payload := map[string]any{
		"title": "Empty Steps Scenario",
		"steps": []map[string]any{},
	}

	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/api/v1/scenarios/seed", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// --- GetSessionInfo tests ---

func TestGetSessionInfo_OwnerCanAccess(t *testing.T) {
	db := freshTestDB(t)
	router := setupTestRouter(db)

	scenario := models.Scenario{
		Name: "info-test", Title: "Info Test", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}), CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	terminalID := "info-terminal-123"
	session := models.ScenarioSession{
		ScenarioID:        scenario.ID,
		UserID:            "test-user-123", // matches setupTestRouter userId
		TerminalSessionID: &terminalID,
		CurrentStep:       1,
		Status:            "active",
		StartedAt:         time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/"+session.ID.String()+"/info", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.Equal(t, session.ID.String(), response["id"])
	assert.Equal(t, scenario.ID.String(), response["scenario_id"])
	assert.Equal(t, "test-user-123", response["user_id"])
	assert.Equal(t, "info-terminal-123", response["terminal_session_id"])
	assert.Equal(t, float64(1), response["current_step"])
	assert.Equal(t, "active", response["status"])
}

func TestGetSessionInfo_NonOwnerGetsForbidden(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name: "info-idor", Title: "Info IDOR", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}), CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "user-A", // different from the user making the request
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	// Create router with user-B (different from session owner)
	router := setupTestRouterWithUser(db, "user-B")

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/"+session.ID.String()+"/info", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// --- Assignment-based access control tests for LaunchScenario ---
//
// The access decision is made before any terminal is provisioned, so a refusal
// is observable as a 403 without a tt-backend. When the gate opens, the launch
// goes on to provision a machine, which this harness cannot do: those tests
// pin only that the answer is NOT the access refusal.

// setupTestRouterWithRoles creates a test router with a custom userId and role list.
func setupTestRouterWithRoles(db *gorm.DB, userID string, roles []string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
		// What RequirePlan guarantees in production: a launch always has a plan.
		c.Set("subscription_plan", &paymentModels.SubscriptionPlan{})
		c.Next()
	})

	launchController := scenarioController.NewScenarioLaunchController(db)

	sessions := api.Group("/scenario-sessions")
	sessions.POST("/launch", launchController.LaunchScenario)

	return r
}

// newLaunchableScenario creates a scenario with one step, the minimum a launch accepts.
func newLaunchableScenario(t *testing.T, db *gorm.DB, name string) models.Scenario {
	return seedScenarioWithSteps(t, db, name, "Step 1")
}

// newGroupWithMember creates a class group and makes userID an active member of it.
func newGroupWithMember(t *testing.T, db *gorm.DB, name, userID string) groupModels.ClassGroup {
	group := createClassGroup(t, db, name, "creator-1", nil)
	addGroupMember(t, db, group.ID, userID, groupModels.GroupMemberRoleMember)
	return group
}

// TestLaunchScenario_NoAssignment_Returns403 verifies that a regular (non-admin) user
// cannot launch a scenario that is NOT assigned to any of their groups.
func TestLaunchScenario_NoAssignment_Returns403(t *testing.T) {
	db := freshTestDB(t)
	scenario := newLaunchableScenario(t, db, "no-assignment-test")

	// No group, no group member, no assignment — user is just a regular member
	router := setupTestRouterWithRoles(db, "regular-user-1", []string{"member"})
	w := postLaunch(router, scenario.ID.String())

	assert.Equal(t, http.StatusForbidden, w.Code, "expected 403 when user has no assignment for the scenario")
}

// TestLaunchScenario_WithGroupAssignment_PassesAccessCheck verifies that a regular
// user whose group HAS an active assignment for the scenario gets past the gate.
func TestLaunchScenario_WithGroupAssignment_PassesAccessCheck(t *testing.T) {
	db := freshTestDB(t)
	scenario := newLaunchableScenario(t, db, "with-assignment-test")
	group := newGroupWithMember(t, db, "test-group-assigned", "assigned-user-1")
	createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")

	router := setupTestRouterWithRoles(db, "assigned-user-1", []string{"member"})
	w := postLaunch(router, scenario.ID.String())

	assert.NotEqual(t, http.StatusForbidden, w.Code, "an active group assignment must open the gate; body=%s", w.Body.String())
}

// TestLaunchScenario_AdminBypassesAssignmentCheck verifies that a platform admin
// gets past the gate without any group assignment.
func TestLaunchScenario_AdminBypassesAssignmentCheck(t *testing.T) {
	db := freshTestDB(t)
	scenario := newLaunchableScenario(t, db, "admin-bypass-test")

	router := setupTestRouterWithRoles(db, "admin-user-1", []string{"admin"})
	w := postLaunch(router, scenario.ID.String())

	assert.NotEqual(t, http.StatusForbidden, w.Code, "an admin needs no assignment; body=%s", w.Body.String())
}

// TestLaunchScenario_ExpiredDeadline_Returns403 verifies that a user whose group
// assignment has a past deadline cannot launch the scenario.
func TestLaunchScenario_ExpiredDeadline_Returns403(t *testing.T) {
	db := freshTestDB(t)
	scenario := newLaunchableScenario(t, db, "expired-deadline-test")
	group := newGroupWithMember(t, db, "test-group-expired", "expired-user-1")
	assignment := createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")
	require.NoError(t, db.Model(assignment).Update("deadline", time.Now().Add(-24*time.Hour)).Error)

	router := setupTestRouterWithRoles(db, "expired-user-1", []string{"member"})
	w := postLaunch(router, scenario.ID.String())

	assert.Equal(t, http.StatusForbidden, w.Code, "expected 403 when assignment deadline has passed")
}

// TestLaunchScenario_InactiveAssignment_Returns403 verifies that a user whose group
// assignment has is_active=false cannot launch the scenario.
func TestLaunchScenario_InactiveAssignment_Returns403(t *testing.T) {
	db := freshTestDB(t)
	scenario := newLaunchableScenario(t, db, "inactive-assignment-test")
	group := newGroupWithMember(t, db, "test-group-inactive", "inactive-user-1")

	// Create assignment then set is_active=false
	// (GORM default:true treats false as zero value and overrides it)
	assignment := createScenarioAssignment(t, db, scenario.ID, &group.ID, nil, "group")
	require.NoError(t, db.Model(assignment).Update("is_active", false).Error)

	router := setupTestRouterWithRoles(db, "inactive-user-1", []string{"member"})
	w := postLaunch(router, scenario.ID.String())

	assert.Equal(t, http.StatusForbidden, w.Code, "expected 403 when assignment is inactive")
}

// --- Available Scenarios endpoint tests ---

// setupAvailableRouter creates a test router with the /scenario-sessions/available route
func setupAvailableRouter(db *gorm.DB, userID string, roles []string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
		c.Next()
	})
	launchController := scenarioController.NewScenarioLaunchController(db)
	sessions := api.Group("/scenario-sessions")
	// InjectOrgContext equivalent: read organization_id from query param into gin context
	sessions.Use(func(c *gin.Context) {
		if orgID := c.Query("organization_id"); orgID != "" {
			c.Set("org_context_id", orgID)
		}
		c.Next()
	})
	sessions.GET("/available", launchController.GetAvailableScenarios)
	return r
}

// TestGetAvailableScenarios_ReturnsOnlyAssigned verifies that a regular user
// only sees scenarios assigned to their group.
func TestGetAvailableScenarios_ReturnsOnlyAssigned(t *testing.T) {
	db := freshTestDB(t)

	// Create 3 scenarios
	scenario1 := models.Scenario{Name: "avail-assigned", Title: "Assigned Scenario", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&scenario1).Error)
	scenario2 := models.Scenario{Name: "avail-other1", Title: "Other Scenario 1", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&scenario2).Error)
	scenario3 := models.Scenario{Name: "avail-other2", Title: "Other Scenario 2", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&scenario3).Error)

	// Create group and add user as member
	group := groupModels.ClassGroup{Name: "avail-group", DisplayName: "Available Group", OwnerUserID: "creator-1"}
	require.NoError(t, db.Omit("Metadata").Create(&group).Error)

	member := groupModels.GroupMember{
		GroupID:  group.ID,
		UserID:   "user-avail-1",
		Role:     groupModels.GroupMemberRoleMember,
		IsActive: true,
		JoinedAt: time.Now(),
	}
	require.NoError(t, db.Omit("Metadata").Create(&member).Error)

	// Assign only scenario1 to the group
	assignment := models.ScenarioAssignment{
		ScenarioID:  scenario1.ID,
		GroupID:     &group.ID,
		Scope:       "group",
		IsActive:    true,
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&assignment).Error)

	router := setupAvailableRouter(db, "user-avail-1", []string{"member"})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/available", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var scenarios []map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &scenarios)
	require.NoError(t, err)
	assert.Len(t, scenarios, 1, "should return only the 1 assigned scenario")
	assert.Equal(t, scenario1.ID.String(), scenarios[0]["id"])
}

// TestGetAvailableScenarios_AdminSeesAll verifies that an admin user
// sees all scenarios regardless of assignments.
func TestGetAvailableScenarios_AdminSeesAll(t *testing.T) {
	db := freshTestDB(t)

	// Create 3 scenarios with no assignments
	scenario1 := models.Scenario{Name: "admin-all-1", Title: "Admin All 1", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&scenario1).Error)
	scenario2 := models.Scenario{Name: "admin-all-2", Title: "Admin All 2", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&scenario2).Error)
	scenario3 := models.Scenario{Name: "admin-all-3", Title: "Admin All 3", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&scenario3).Error)

	router := setupAvailableRouter(db, "admin-user-all", []string{"admin"})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/available", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var scenarios []map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &scenarios)
	require.NoError(t, err)
	assert.Len(t, scenarios, 3, "admin should see all 3 scenarios")
}

// TestGetAvailableScenarios_EmptyWhenNoAssignments verifies that a user
// in a group with no scenario assignments gets an empty array.
func TestGetAvailableScenarios_EmptyWhenNoAssignments(t *testing.T) {
	db := freshTestDB(t)

	// Create a scenario (but don't assign it)
	scenario := models.Scenario{Name: "empty-test", Title: "Empty Test", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&scenario).Error)

	// Create group and add user as member
	group := groupModels.ClassGroup{Name: "empty-group", DisplayName: "Empty Group", OwnerUserID: "creator-1"}
	require.NoError(t, db.Omit("Metadata").Create(&group).Error)

	member := groupModels.GroupMember{
		GroupID:  group.ID,
		UserID:   "user-empty-1",
		Role:     groupModels.GroupMemberRoleMember,
		IsActive: true,
		JoinedAt: time.Now(),
	}
	require.NoError(t, db.Omit("Metadata").Create(&member).Error)

	router := setupAvailableRouter(db, "user-empty-1", []string{"member"})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/available", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var scenarios []map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &scenarios)
	require.NoError(t, err)
	assert.Len(t, scenarios, 0, "should return empty array when no assignments exist")
}

// TestGetAvailableScenarios_ExcludesExpiredAndInactive verifies that only active
// assignments with no past deadline are returned.
func TestGetAvailableScenarios_ExcludesExpiredAndInactive(t *testing.T) {
	db := freshTestDB(t)

	// Create 3 scenarios
	activeScenario := models.Scenario{Name: "filter-active", Title: "Active Scenario", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&activeScenario).Error)
	expiredScenario := models.Scenario{Name: "filter-expired", Title: "Expired Scenario", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&expiredScenario).Error)
	inactiveScenario := models.Scenario{Name: "filter-inactive", Title: "Inactive Scenario", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&inactiveScenario).Error)

	// Create group and add user as member
	group := groupModels.ClassGroup{Name: "filter-group", DisplayName: "Filter Group", OwnerUserID: "creator-1"}
	require.NoError(t, db.Omit("Metadata").Create(&group).Error)

	member := groupModels.GroupMember{
		GroupID:  group.ID,
		UserID:   "user-filter-1",
		Role:     groupModels.GroupMemberRoleMember,
		IsActive: true,
		JoinedAt: time.Now(),
	}
	require.NoError(t, db.Omit("Metadata").Create(&member).Error)

	// Active assignment (no deadline, is_active=true)
	activeAssignment := models.ScenarioAssignment{
		ScenarioID:  activeScenario.ID,
		GroupID:     &group.ID,
		Scope:       "group",
		IsActive:    true,
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&activeAssignment).Error)

	// Expired assignment (past deadline)
	pastDeadline := time.Now().Add(-24 * time.Hour)
	expiredAssignment := models.ScenarioAssignment{
		ScenarioID:  expiredScenario.ID,
		GroupID:     &group.ID,
		Scope:       "group",
		IsActive:    true,
		Deadline:    &pastDeadline,
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&expiredAssignment).Error)

	// Inactive assignment (is_active=false)
	inactiveAssignment := models.ScenarioAssignment{
		ScenarioID:  inactiveScenario.ID,
		GroupID:     &group.ID,
		Scope:       "group",
		IsActive:    true,
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&inactiveAssignment).Error)
	require.NoError(t, db.Model(&inactiveAssignment).Update("is_active", false).Error)

	router := setupAvailableRouter(db, "user-filter-1", []string{"member"})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/available", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var scenarios []map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &scenarios)
	require.NoError(t, err)
	assert.Len(t, scenarios, 1, "should return only the active, non-expired scenario")
	assert.Equal(t, activeScenario.ID.String(), scenarios[0]["id"])
}

// TestGetAvailableScenarios_IncludesOrgAssignment verifies that a user
// sees scenarios assigned to their organization even if not assigned to their group.
func TestGetAvailableScenarios_IncludesOrgAssignment(t *testing.T) {
	db := freshTestDB(t)

	// Create a scenario
	scenario := models.Scenario{Name: "org-avail", Title: "Org Available", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}), CreatedByID: "creator-1"}
	require.NoError(t, db.Create(&scenario).Error)

	// Create organization and add user as org member
	org := orgModels.Organization{Name: "test-org-avail", DisplayName: "Test Org Avail", OwnerUserID: "creator-1"}
	require.NoError(t, db.Omit("Metadata").Create(&org).Error)

	orgMember := orgModels.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         "user-org-1",
		Role:           orgModels.OrgRoleMember,
		IsActive:       true,
		JoinedAt:       time.Now(),
	}
	require.NoError(t, db.Omit("Metadata").Create(&orgMember).Error)

	// Assign scenario to the org (scope="org"), NOT to any group
	assignment := models.ScenarioAssignment{
		ScenarioID:     scenario.ID,
		OrganizationID: &org.ID,
		Scope:          "org",
		IsActive:       true,
		CreatedByID:    "creator-1",
	}
	require.NoError(t, db.Create(&assignment).Error)

	router := setupAvailableRouter(db, "user-org-1", []string{"member"})

	// Must pass organization_id to see org-scoped scenarios (org-aware filtering)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/v1/scenario-sessions/available?organization_id="+org.ID.String(), nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var scenarios []map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &scenarios)
	require.NoError(t, err)
	assert.Len(t, scenarios, 1, "should return the org-assigned scenario when org context is provided")
	assert.Equal(t, scenario.ID.String(), scenarios[0]["id"])
}
