package scenarios_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// pushFileCall records a single PushFile invocation for assertion.
type pushFileCall struct {
	sessionID  string
	targetPath string
	content    string
	mode       string
}

// capturingVerificationService records PushFile calls so tests can inspect
// which paths were used when deploying flags to the container.
type capturingVerificationService struct {
	pushCalls []pushFileCall
}

func (c *capturingVerificationService) VerifyStep(terminalSessionID string, step *models.ScenarioStep) (bool, string, error) {
	return true, "", nil
}

func (c *capturingVerificationService) PushFile(sessionID string, targetPath string, content string, mode string) error {
	c.pushCalls = append(c.pushCalls, pushFileCall{sessionID, targetPath, content, mode})
	return nil
}

func (c *capturingVerificationService) WriteToConsole(sessionID string, text string) error {
	return nil
}
func (c *capturingVerificationService) ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (int, string, string, error) {
	return 0, "", "", nil
}

func TestDeployFlags_WorldPathPreserved(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "world-path-test",
		Title:        "World Path Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "test-secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "Do something", HasFlag: true, FlagPath: "/World/flags/step1.flag"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	// The /World/ path should be preserved as-is, not rewritten to /tmp/
	require.Len(t, verifySvc.pushCalls, 1)
	assert.Equal(t, "/World/flags/step1.flag", verifySvc.pushCalls[0].targetPath)
	assert.Equal(t, "terminal-abc", verifySvc.pushCalls[0].sessionID)
}

func TestDeployFlags_TmpPathPreserved(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "tmp-path-test",
		Title:        "Tmp Path Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "test-secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "Do something", HasFlag: true, FlagPath: "/tmp/myflags/step1.flag"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	require.Len(t, verifySvc.pushCalls, 1)
	assert.Equal(t, "/tmp/myflags/step1.flag", verifySvc.pushCalls[0].targetPath)
}

func TestDeployFlags_HomePathPreserved(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "home-path-test",
		Title:        "Home Path Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "test-secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "Do something", HasFlag: true, FlagPath: "/home/student/.hidden_flag"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	require.Len(t, verifySvc.pushCalls, 1)
	assert.Equal(t, "/home/student/.hidden_flag", verifySvc.pushCalls[0].targetPath)
}

func TestDeployFlags_PathTraversalRejected(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "traversal-test",
		Title:        "Traversal Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "test-secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "Do something", HasFlag: true, FlagPath: "/tmp/../etc/shadow"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	// Path traversal should be rejected — no PushFile call should happen for that flag
	assert.Empty(t, verifySvc.pushCalls, "path traversal should be rejected, no PushFile call expected")
}

func TestDeployFlags_DisallowedPathRewrittenToDefault(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "disallowed-path-test",
		Title:        "Disallowed Path Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "test-secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "Do something", HasFlag: true, FlagPath: "/etc/evil.flag"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	// Disallowed path should be rejected — no PushFile call
	assert.Empty(t, verifySvc.pushCalls, "disallowed path should be rejected, no PushFile call expected")
}

func TestDeployFlags_EmptyPathDeploysNothing(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "empty-path-test",
		Title:        "Empty Path Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "test-secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "Do something", HasFlag: true, FlagPath: ""},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	// A step that declares no path places its own flag, through its background
	// script, which receives the value in OCF_FLAG_CURRENT. Writing a fallback
	// put the answer at a guessable /tmp path and solved, by listing /tmp, any
	// step whose point was working out where to look. crash_traps already
	// skipped deployment for the same reason; the rule is about who owns
	// placement, not about that one flavour of scenario.
	assert.Empty(t, verifySvc.pushCalls,
		"a step with no FlagPath must have nothing written on its behalf")
}

func TestDeployFlags_CrashTraps_EmptyPathSkipped(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "crash-traps-empty-path",
		Title:        "Crash Traps Empty Path",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}),
		FlagsEnabled: true,
		FlagSecret:   "test-secret",
		CrashTraps:   true,
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 0", TextContent: "Warmup", HasFlag: true, FlagPath: "/home/student/.the_key"},
		{ScenarioID: scenario.ID, Order: 1, Title: "Step 1", TextContent: "Env vars", HasFlag: true, FlagPath: ""},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	// For crash_traps: step 0 has a custom path → deployed as file.
	// The challenge config is also pushed (for setup.sh).
	// Step 1 has empty path → NOT deployed as file (setup.sh handles it).
	var flagPushes []pushFileCall
	for _, call := range verifySvc.pushCalls {
		if call.targetPath != "/tmp/challenge_config.json" {
			flagPushes = append(flagPushes, call)
		}
	}
	require.Len(t, flagPushes, 1, "only step 0 flag should be deployed as file")
	assert.Equal(t, "/home/student/.the_key", flagPushes[0].targetPath)
}

func TestDeployFlags_CustomAllowedPaths_Accepted(t *testing.T) {
	db := freshTestDB(t)

	// Scenario with custom allowed paths that include /etc/ (normally disallowed)
	scenario := models.Scenario{
		Name:             "custom-allowed-paths",
		Title:            "Custom Allowed Paths",
		Machines:         models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled:     true,
		FlagSecret:       "test-secret",
		CreatedByID:      "creator-1",
		AllowedFlagPaths: "/etc/,/srv/",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "Do something", HasFlag: true, FlagPath: "/etc/challenge/flag.txt"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	// /etc/ path should be accepted because AllowedFlagPaths includes it
	require.Len(t, verifySvc.pushCalls, 1)
	assert.Equal(t, "/etc/challenge/flag.txt", verifySvc.pushCalls[0].targetPath)
}

func TestDeployFlags_CustomAllowedPaths_Rejected(t *testing.T) {
	db := freshTestDB(t)

	// Scenario with custom allowed paths that does NOT include /tmp/
	scenario := models.Scenario{
		Name:             "custom-paths-rejected",
		Title:            "Custom Paths Rejected",
		Machines:         models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled:     true,
		FlagSecret:       "test-secret",
		CreatedByID:      "creator-1",
		AllowedFlagPaths: "/etc/,/srv/",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "Do something", HasFlag: true, FlagPath: "/tmp/flag.txt"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	// /tmp/ is NOT in the custom allowed paths, so it should be rejected
	assert.Empty(t, verifySvc.pushCalls, "/tmp/ path should be rejected when custom AllowedFlagPaths does not include it")
}

func TestDeployFlags_EmptyAllowedPaths_FallsBackToDefaults(t *testing.T) {
	db := freshTestDB(t)

	// Scenario with empty AllowedFlagPaths — should use hardcoded defaults
	scenario := models.Scenario{
		Name:             "empty-allowed-paths",
		Title:            "Empty Allowed Paths",
		Machines:         models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled:     true,
		FlagSecret:       "test-secret",
		CreatedByID:      "creator-1",
		AllowedFlagPaths: "",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "Do something", HasFlag: true, FlagPath: "/home/student/.flag"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	// /home/ is in the default allowed paths, so it should be accepted
	require.Len(t, verifySvc.pushCalls, 1)
	assert.Equal(t, "/home/student/.flag", verifySvc.pushCalls[0].targetPath)
}

func TestDeployFlags_CrashTraps_CustomPathStillDeployed(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "crash-traps-custom-path",
		Title:        "Crash Traps Custom Path",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"}),
		FlagsEnabled: true,
		FlagSecret:   "test-secret",
		CrashTraps:   true,
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 0", TextContent: "Warmup", HasFlag: true, FlagPath: "/home/student/.the_key"},
		{ScenarioID: scenario.ID, Order: 1, Title: "Step 1", TextContent: "Secret", HasFlag: true, FlagPath: "/var/secret/level2_key.txt"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &capturingVerificationService{}
	flagSvc := services.NewFlagService()
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "terminal-abc", "")
	require.NoError(t, err)
	require.NotNil(t, session)

	// Both steps have custom paths — both should be deployed even in crash_traps mode
	var flagPushes []pushFileCall
	for _, call := range verifySvc.pushCalls {
		if call.targetPath != "/tmp/challenge_config.json" {
			flagPushes = append(flagPushes, call)
		}
	}
	// Only step 0 is deployed at start (step 1 deploys on transition)
	require.Len(t, flagPushes, 1)
	assert.Equal(t, "/home/student/.the_key", flagPushes[0].targetPath)
}
