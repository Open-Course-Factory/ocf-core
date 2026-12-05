package scenarios_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// Mock implementations

type mockFlagService struct {
	flags       []models.ScenarioFlag
	validateRes bool
}

func (m *mockFlagService) GenerateFlags(scenario *models.Scenario, sessionID uuid.UUID, userID string) []models.ScenarioFlag {
	result := make([]models.ScenarioFlag, 0, len(scenario.Steps))
	for _, step := range scenario.Steps {
		if step.HasFlag {
			flag := models.ScenarioFlag{
				SessionID:    sessionID,
				StepOrder:    step.Order,
				ExpectedFlag: "flag{test-" + userID + "}",
			}
			result = append(result, flag)
		}
	}
	m.flags = result
	return result
}

func (m *mockFlagService) ValidateFlag(expected string, submitted string) bool {
	return m.validateRes
}

type execCall struct {
	sessionID string
	command   []string
	// env is what tt-backend forwards to Incus as the process environment.
	// It is where per-step secrets travel, so tests assert on it directly.
	env     map[string]string
	timeout int
}

type mockVerificationService struct {
	passed    bool
	output    string
	err       error
	execCalls []execCall
	execErr   error
	// pushCalls records every file pushed into the container — flags land
	// this way when their step declares a FlagPath.
	pushCalls []pushFileCall
	// execStdout is what every exec prints, for scripts whose output OCF reads.
	execStdout string
}

func (m *mockVerificationService) VerifyStep(terminalSessionID string, step *models.ScenarioStep) (bool, string, error) {
	return m.passed, m.output, m.err
}

func (m *mockVerificationService) PushFile(sessionID string, targetPath string, content string, mode string) error {
	m.pushCalls = append(m.pushCalls, pushFileCall{sessionID, targetPath, content, mode})
	return nil
}

func (m *mockVerificationService) WriteToConsole(sessionID string, text string) error {
	return nil
}
func (m *mockVerificationService) ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (int, string, string, error) {
	m.execCalls = append(m.execCalls, execCall{sessionID, command, env, timeout})
	if m.execErr != nil {
		return -1, "", "", m.execErr
	}
	return 0, m.execStdout, "", nil
}

func TestScenarioSessionService_StartScenario(t *testing.T) {
	db := freshTestDB(t)

	// Create a test scenario
	scenario := models.Scenario{
		Name:         "test-scenario",
		Title:        "Test Scenario",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "secret123",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	// Create steps
	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", TextContent: "First step", HasFlag: true},
		{ScenarioID: scenario.ID, Order: 1, Title: "Step 2", TextContent: "Second step", HasFlag: true},
		{ScenarioID: scenario.ID, Order: 2, Title: "Step 3", TextContent: "Third step", HasFlag: true},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	flagSvc := &mockFlagService{validateRes: true}
	verifySvc := &mockVerificationService{}

	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "test-terminal-123", "")

	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, session.ID)
	assert.Equal(t, scenario.ID, session.ScenarioID)
	assert.Equal(t, "student-1", session.UserID)
	require.NotNil(t, session.TerminalSessionID)
	assert.Equal(t, "test-terminal-123", *session.TerminalSessionID)
	assert.Equal(t, 0, session.CurrentStep)
	assert.Equal(t, "active", session.Status)
	assert.False(t, session.StartedAt.IsZero())

	// Check step progress was created
	assert.Len(t, session.StepProgress, 3)

	// Find progress by step order
	progressMap := make(map[int]models.ScenarioStepProgress)
	for _, sp := range session.StepProgress {
		progressMap[sp.StepOrder] = sp
	}
	assert.Equal(t, "active", progressMap[0].Status)
	assert.Equal(t, "locked", progressMap[1].Status)
	assert.Equal(t, "locked", progressMap[2].Status)

	// Flags should have been generated
	assert.Len(t, session.Flags, 3)
}

func TestScenarioSessionService_StartScenario_NoSteps(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "empty-scenario",
		Title:       "Empty",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "alpine"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "test-terminal-456", "")

	assert.Error(t, err)
	assert.Nil(t, session)
	assert.Contains(t, err.Error(), "no steps")
}

func TestScenarioSessionService_GetCurrentStep(t *testing.T) {
	db := freshTestDB(t)

	// Create scenario and steps
	scenario := models.Scenario{
		Name:        "test-get-step",
		Title:       "Get Step Test",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step1 := models.ScenarioStep{
		ScenarioID:  scenario.ID,
		Order:       0,
		Title:       "First Step",
		TextContent: "Do the first thing",
		HintContent: "Here is a hint",
		HasFlag:     true,
	}
	require.NoError(t, db.Create(&step1).Error)

	step2 := models.ScenarioStep{
		ScenarioID:  scenario.ID,
		Order:       1,
		Title:       "Second Step",
		TextContent: "Do the second thing",
	}
	require.NoError(t, db.Create(&step2).Error)

	// Create session at step 0
	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "student-1",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	// Create step progress
	progress := models.ScenarioStepProgress{
		SessionID: session.ID,
		StepOrder: 0,
		Status:    "active",
	}
	require.NoError(t, db.Create(&progress).Error)

	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})

	result, err := sessionSvc.GetCurrentStep(session.ID)

	require.NoError(t, err)
	assert.Equal(t, 0, result.StepOrder)
	assert.Equal(t, "First Step", result.Title)
	assert.Equal(t, "Do the first thing", result.Text)
	assert.Equal(t, "Here is a hint", result.Hint)
	assert.Equal(t, "active", result.Status)
	assert.True(t, result.HasFlag)
}

func TestScenarioSessionService_VerifyAndAdvance(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "verify-test",
		Title:       "Verify Test",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step1 := models.ScenarioStep{
		ScenarioID:   scenario.ID,
		Order:        0,
		Title:        "Step 1",
		VerifyScript: "#!/bin/bash\ntrue",
	}
	require.NoError(t, db.Create(&step1).Error)

	step2 := models.ScenarioStep{
		ScenarioID: scenario.ID,
		Order:      1,
		Title:      "Step 2",
	}
	require.NoError(t, db.Create(&step2).Error)

	terminalID := "terminal-abc"
	session := models.ScenarioSession{
		ScenarioID:        scenario.ID,
		UserID:            "student-1",
		CurrentStep:       0,
		Status:            "active",
		StartedAt:         time.Now(),
		TerminalSessionID: &terminalID,
	}
	require.NoError(t, db.Create(&session).Error)

	// Create step progress
	sp1 := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 0, Status: "active"}
	sp2 := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 1, Status: "locked"}
	require.NoError(t, db.Create(&sp1).Error)
	require.NoError(t, db.Create(&sp2).Error)

	verifySvc := &mockVerificationService{passed: true, output: "OK"}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)

	result, err := sessionSvc.VerifyCurrentStep(session.ID)

	require.NoError(t, err)
	assert.True(t, result.Passed)
	assert.Equal(t, "OK", result.Output)
	require.NotNil(t, result.NextStep)
	assert.Equal(t, 1, *result.NextStep)

	// Verify session was advanced
	var updatedSession models.ScenarioSession
	db.First(&updatedSession, "id = ?", session.ID)
	assert.Equal(t, 1, updatedSession.CurrentStep)
	assert.Equal(t, "active", updatedSession.Status)

	// Verify step 1 progress was completed
	var updatedSP1 models.ScenarioStepProgress
	db.First(&updatedSP1, "session_id = ? AND step_order = 0", session.ID)
	assert.Equal(t, "completed", updatedSP1.Status)
	assert.Equal(t, 1, updatedSP1.VerifyAttempts)
	assert.NotNil(t, updatedSP1.CompletedAt)

	// Verify step 2 was unlocked
	var updatedSP2 models.ScenarioStepProgress
	db.First(&updatedSP2, "session_id = ? AND step_order = 1", session.ID)
	assert.Equal(t, "active", updatedSP2.Status)
}

func TestScenarioSessionService_VerifyLastStep_CompletesSession(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "verify-last",
		Title:       "Last Step Test",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{
		ScenarioID:   scenario.ID,
		Order:        0,
		Title:        "Only Step",
		VerifyScript: "#!/bin/bash\ntrue",
	}
	require.NoError(t, db.Create(&step).Error)

	terminalID := "terminal-xyz"
	session := models.ScenarioSession{
		ScenarioID:        scenario.ID,
		UserID:            "student-1",
		CurrentStep:       0,
		Status:            "active",
		StartedAt:         time.Now(),
		TerminalSessionID: &terminalID,
	}
	require.NoError(t, db.Create(&session).Error)

	sp := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 0, Status: "active"}
	require.NoError(t, db.Create(&sp).Error)

	verifySvc := &mockVerificationService{passed: true, output: "Done"}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)

	result, err := sessionSvc.VerifyCurrentStep(session.ID)

	require.NoError(t, err)
	assert.True(t, result.Passed)
	assert.Nil(t, result.NextStep)

	// Session should be completed
	var updatedSession models.ScenarioSession
	db.First(&updatedSession, "id = ?", session.ID)
	assert.Equal(t, "completed", updatedSession.Status)
	assert.NotNil(t, updatedSession.CompletedAt)
}

func TestScenarioSessionService_VerifyNoTerminal(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "no-terminal",
		Title:       "No Terminal",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Step 1"}
	require.NoError(t, db.Create(&step).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "student-1",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
		// No terminal session ID
	}
	require.NoError(t, db.Create(&session).Error)

	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})

	result, err := sessionSvc.VerifyCurrentStep(session.ID)

	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "no terminal session")
}

func TestScenarioSessionService_SubmitCorrectFlag(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "flag-test",
		Title:        "Flag Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", HasFlag: true}
	require.NoError(t, db.Create(&step).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "student-1",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	flag := models.ScenarioFlag{
		SessionID:    session.ID,
		StepOrder:    0,
		ExpectedFlag: "flag{correct-answer}",
	}
	require.NoError(t, db.Create(&flag).Error)

	flagSvc := &mockFlagService{validateRes: true}
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, &mockVerificationService{})

	result, err := sessionSvc.SubmitFlag(session.ID, "flag{correct-answer}")

	require.NoError(t, err)
	assert.True(t, result.Correct)
	assert.Equal(t, "Correct flag", result.Message)

	// Verify flag was updated in DB
	var updatedFlag models.ScenarioFlag
	db.First(&updatedFlag, "id = ?", flag.ID)
	assert.True(t, updatedFlag.IsCorrect)
	require.NotNil(t, updatedFlag.SubmittedFlag)
	assert.Equal(t, "flag{correct-answer}", *updatedFlag.SubmittedFlag)
	assert.NotNil(t, updatedFlag.SubmittedAt)
}

func TestScenarioSessionService_SubmitIncorrectFlag(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "flag-wrong",
		Title:        "Wrong Flag Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", HasFlag: true}
	require.NoError(t, db.Create(&step).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "student-1",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	flag := models.ScenarioFlag{
		SessionID:    session.ID,
		StepOrder:    0,
		ExpectedFlag: "flag{correct-answer}",
	}
	require.NoError(t, db.Create(&flag).Error)

	flagSvc := &mockFlagService{validateRes: false}
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, &mockVerificationService{})

	result, err := sessionSvc.SubmitFlag(session.ID, "flag{wrong}")

	require.NoError(t, err)
	assert.False(t, result.Correct)
	assert.Equal(t, "Incorrect flag", result.Message)

	// Verify flag was updated but not marked correct
	var updatedFlag models.ScenarioFlag
	db.First(&updatedFlag, "id = ?", flag.ID)
	assert.False(t, updatedFlag.IsCorrect)
	require.NotNil(t, updatedFlag.SubmittedFlag)
	assert.Equal(t, "flag{wrong}", *updatedFlag.SubmittedFlag)
}

func TestScenarioSessionService_AbandonSession(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "abandon-test",
		Title:       "Abandon Test",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "student-1",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})

	err := sessionSvc.AbandonSession(session.ID)

	require.NoError(t, err)

	var updatedSession models.ScenarioSession
	db.First(&updatedSession, "id = ?", session.ID)
	assert.Equal(t, "abandoned", updatedSession.Status)
}

func TestScenarioSessionService_AbandonSession_NotFound(t *testing.T) {
	db := freshTestDB(t)

	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})

	err := sessionSvc.AbandonSession(uuid.New())

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "session not found")
}

func TestScenarioSessionService_ConcurrentStartNoDuplicates(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "concurrent-test",
		Title:       "Concurrent Test",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{
		ScenarioID: scenario.ID,
		Order:      0,
		Title:      "Step 1",
		HasFlag:    false,
	}
	require.NoError(t, db.Create(&step).Error)

	// Create active terminals so the zombie-detection logic doesn't auto-abandon
	for i := range 2 {
		utk := terminalModels.UserTerminalKey{
			UserID:   "student-concurrent",
			APIKey:   fmt.Sprintf("key-concurrent-%d", i),
			KeyName:  fmt.Sprintf("key-%d", i),
			IsActive: true,
		}
		require.NoError(t, db.Create(&utk).Error)

		terminal := terminalModels.Terminal{
			SessionID:         fmt.Sprintf("terminal-%d", i),
			UserID:            "student-concurrent",
			State:             "running",
			ExpiresAt:         time.Now().Add(1 * time.Hour),
			InstanceType:      "ubuntu:22.04",
			UserTerminalKeyID: utk.ID,
		}
		require.NoError(t, db.Create(&terminal).Error)
	}

	flagSvc := &mockFlagService{}
	verifySvc := &mockVerificationService{}
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	const goroutines = 2
	results := make([]*models.ScenarioSession, goroutines)
	errs := make([]error, goroutines)

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := range goroutines {
		go func(idx int) {
			defer wg.Done()
			session, err := sessionSvc.StartScenario("student-concurrent", scenario.ID, fmt.Sprintf("terminal-%d", idx), "")
			results[idx] = session
			errs[idx] = err
		}(i)
	}
	wg.Wait()

	// Exactly one should succeed and one should fail (duplicate prevention)
	successCount := 0
	failCount := 0
	for i := range goroutines {
		if errs[i] == nil && results[i] != nil {
			successCount++
		} else {
			failCount++
		}
	}

	assert.Equal(t, 1, successCount, "exactly one session should be created")
	assert.Equal(t, 1, failCount, "exactly one attempt should fail")

	// Verify only one session exists in DB
	var count int64
	db.Model(&models.ScenarioSession{}).Where("user_id = ? AND scenario_id = ?", "student-concurrent", scenario.ID).Count(&count)
	assert.Equal(t, int64(1), count, "only one session should exist in DB")
}

// Verify that the DTO types match what the service returns
func TestScenarioSessionService_ResponseTypes(t *testing.T) {
	// Compile-time check that returned types match expected DTOs
	var _ *dto.CurrentStepResponse
	var _ *dto.VerifyStepResponse
	var _ *dto.SubmitFlagResponse
}

func TestScenarioSessionService_StartScenario_ExecutesBackgroundScript(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "bg-script-start",
		Title:        "BG Script Start",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: false,
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{
		ScenarioID:       scenario.ID,
		Order:            0,
		Title:            "Step 1",
		BackgroundScript: "echo setup",
	}
	require.NoError(t, db.Create(&step).Error)

	verifySvc := &mockVerificationService{}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "test-terminal", "")

	require.NoError(t, err)
	require.NotNil(t, session)
	assert.Equal(t, "provisioning", session.Status)

	// Wait for async setup goroutine to complete
	for range 50 {
		var s models.ScenarioSession
		db.First(&s, "id = ?", session.ID)
		if s.Status == "active" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	require.Len(t, verifySvc.execCalls, 1)
	assert.Equal(t, "test-terminal", verifySvc.execCalls[0].sessionID)
	assert.Equal(t, []string{"/bin/sh", "-c", "set -e\necho setup"}, verifySvc.execCalls[0].command)
	assert.Equal(t, 300, verifySvc.execCalls[0].timeout) // step 0 gets 5-minute timeout
}

func TestScenarioSessionService_StartScenario_SkipsEmptyBackgroundScript(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "bg-script-empty",
		Title:        "BG Script Empty",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: false,
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{
		ScenarioID:       scenario.ID,
		Order:            0,
		Title:            "Step 1",
		BackgroundScript: "",
	}
	require.NoError(t, db.Create(&step).Error)

	verifySvc := &mockVerificationService{}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "test-terminal", "")

	require.NoError(t, err)
	require.NotNil(t, session)
	assert.Len(t, verifySvc.execCalls, 0)
}

func TestScenarioSessionService_VerifyAndAdvance_ExecutesNextBackgroundScript(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "bg-script-advance",
		Title:       "BG Script Advance",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step0 := models.ScenarioStep{
		ScenarioID:   scenario.ID,
		Order:        0,
		Title:        "Step 1",
		VerifyScript: "#!/bin/bash\ntrue",
	}
	step1 := models.ScenarioStep{
		ScenarioID:       scenario.ID,
		Order:            1,
		Title:            "Step 2",
		BackgroundScript: "echo step1-init",
	}
	require.NoError(t, db.Create(&step0).Error)
	require.NoError(t, db.Create(&step1).Error)

	terminalID := "terminal-bg-advance"
	session := models.ScenarioSession{
		ScenarioID:        scenario.ID,
		UserID:            "student-1",
		CurrentStep:       0,
		Status:            "active",
		StartedAt:         time.Now(),
		TerminalSessionID: &terminalID,
	}
	require.NoError(t, db.Create(&session).Error)

	sp0 := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 0, Status: "active"}
	sp1 := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 1, Status: "locked"}
	require.NoError(t, db.Create(&sp0).Error)
	require.NoError(t, db.Create(&sp1).Error)

	verifySvc := &mockVerificationService{passed: true, output: "OK"}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)

	result, err := sessionSvc.VerifyCurrentStep(session.ID)

	require.NoError(t, err)
	assert.True(t, result.Passed)
	require.NotNil(t, result.NextStep)
	assert.Equal(t, 1, *result.NextStep)
	require.True(t, len(verifySvc.execCalls) >= 1)
	assert.Equal(t, []string{"/bin/sh", "-c", "set -e\necho step1-init"}, verifySvc.execCalls[len(verifySvc.execCalls)-1].command)
	assert.Equal(t, 30, verifySvc.execCalls[len(verifySvc.execCalls)-1].timeout)
}

func TestScenarioSessionService_VerifyLastStep_NoBackgroundExec(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "bg-script-last",
		Title:       "BG Script Last",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{
		ScenarioID:   scenario.ID,
		Order:        0,
		Title:        "Only Step",
		VerifyScript: "#!/bin/bash\ntrue",
	}
	require.NoError(t, db.Create(&step).Error)

	terminalID := "terminal-bg-last"
	session := models.ScenarioSession{
		ScenarioID:        scenario.ID,
		UserID:            "student-1",
		CurrentStep:       0,
		Status:            "active",
		StartedAt:         time.Now(),
		TerminalSessionID: &terminalID,
	}
	require.NoError(t, db.Create(&session).Error)

	sp := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 0, Status: "active"}
	require.NoError(t, db.Create(&sp).Error)

	verifySvc := &mockVerificationService{passed: true, output: "Done"}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)

	result, err := sessionSvc.VerifyCurrentStep(session.ID)

	require.NoError(t, err)
	assert.True(t, result.Passed)
	assert.Nil(t, result.NextStep)
	assert.Len(t, verifySvc.execCalls, 0)
}

func TestScenarioSessionService_SubmitFlag_AdvanceExecutesBackgroundScript(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "bg-script-flag",
		Title:        "BG Script Flag",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step0 := models.ScenarioStep{
		ScenarioID: scenario.ID,
		Order:      0,
		Title:      "Step 1",
		HasFlag:    true,
	}
	step1 := models.ScenarioStep{
		ScenarioID:       scenario.ID,
		Order:            1,
		Title:            "Step 2",
		BackgroundScript: "echo flag-advance",
	}
	require.NoError(t, db.Create(&step0).Error)
	require.NoError(t, db.Create(&step1).Error)

	terminalID := "terminal-bg-flag"
	session := models.ScenarioSession{
		ScenarioID:        scenario.ID,
		UserID:            "student-1",
		CurrentStep:       0,
		Status:            "active",
		StartedAt:         time.Now(),
		TerminalSessionID: &terminalID,
	}
	require.NoError(t, db.Create(&session).Error)

	sp0 := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 0, Status: "active"}
	sp1 := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 1, Status: "locked"}
	require.NoError(t, db.Create(&sp0).Error)
	require.NoError(t, db.Create(&sp1).Error)

	flag := models.ScenarioFlag{
		SessionID:    session.ID,
		StepOrder:    0,
		ExpectedFlag: "flag{correct}",
	}
	require.NoError(t, db.Create(&flag).Error)

	flagSvc := &mockFlagService{validateRes: true}
	verifySvc := &mockVerificationService{}
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, verifySvc)

	result, err := sessionSvc.SubmitFlag(session.ID, "flag{test}")

	require.NoError(t, err)
	assert.True(t, result.Correct)
	require.NotNil(t, result.NextStep)
	assert.Equal(t, 1, *result.NextStep)
	require.True(t, len(verifySvc.execCalls) >= 1)
	assert.Equal(t, []string{"/bin/sh", "-c", "set -e\necho flag-advance"}, verifySvc.execCalls[len(verifySvc.execCalls)-1].command)
}

func TestScenarioSessionService_SubmitFlag_LockedAfterMaxAttempts(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "flag-lockout",
		Title:        "Flag Lockout Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", HasFlag: true}
	require.NoError(t, db.Create(&step).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "student-1",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	flag := models.ScenarioFlag{
		SessionID:    session.ID,
		StepOrder:    0,
		ExpectedFlag: "flag{correct-answer}",
		FlagAttempts: 20, // At the limit
	}
	require.NoError(t, db.Create(&flag).Error)

	flagSvc := &mockFlagService{validateRes: true}
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, &mockVerificationService{})

	result, err := sessionSvc.SubmitFlag(session.ID, "flag{correct-answer}")

	require.NoError(t, err)
	assert.False(t, result.Correct)
	assert.Contains(t, result.Message, "Too many attempts")
}

func TestScenarioSessionService_SubmitFlag_StillWorksAt19Attempts(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "flag-under-limit",
		Title:        "Flag Under Limit Test",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", HasFlag: true}
	require.NoError(t, db.Create(&step).Error)

	session := models.ScenarioSession{
		ScenarioID:  scenario.ID,
		UserID:      "student-1",
		CurrentStep: 0,
		Status:      "active",
		StartedAt:   time.Now(),
	}
	require.NoError(t, db.Create(&session).Error)

	sp := models.ScenarioStepProgress{SessionID: session.ID, StepOrder: 0, Status: "active"}
	require.NoError(t, db.Create(&sp).Error)

	flag := models.ScenarioFlag{
		SessionID:    session.ID,
		StepOrder:    0,
		ExpectedFlag: "flag{correct-answer}",
		FlagAttempts: 19, // One below the limit
	}
	require.NoError(t, db.Create(&flag).Error)

	flagSvc := &mockFlagService{validateRes: true}
	sessionSvc := services.NewScenarioSessionService(db, flagSvc, &mockVerificationService{})

	result, err := sessionSvc.SubmitFlag(session.ID, "flag{correct-answer}")

	require.NoError(t, err)
	assert.True(t, result.Correct)
	assert.Equal(t, "Correct flag", result.Message)
}

func TestScenarioSessionService_BackgroundScript_Error_DoesNotFailStart(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "bg-script-error",
		Title:        "BG Script Error",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: false,
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	step := models.ScenarioStep{
		ScenarioID:       scenario.ID,
		Order:            0,
		Title:            "Step 1",
		BackgroundScript: "echo fail",
	}
	require.NoError(t, db.Create(&step).Error)

	verifySvc := &mockVerificationService{execErr: fmt.Errorf("container unavailable")}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)

	session, err := sessionSvc.StartScenario("student-1", scenario.ID, "test-terminal", "")

	require.NoError(t, err)
	require.NotNil(t, session)
	assert.Equal(t, "provisioning", session.Status)

	// Wait for async setup — should fail since exec errors
	for range 50 {
		var s models.ScenarioSession
		db.First(&s, "id = ?", session.ID)
		if s.Status != "provisioning" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	var final models.ScenarioSession
	db.First(&final, "id = ?", session.ID)
	assert.Equal(t, "setup_failed", final.Status)
}

// --- Unique active session index tests ---

func TestScenarioSession_DuplicateActiveSession_ReturnsError(t *testing.T) {
	db := freshTestDB(t)

	scenarioID := uuid.New()
	userID := "user-1"

	session1 := models.ScenarioSession{
		ScenarioID: scenarioID,
		UserID:     userID,
		Status:     "active",
		StartedAt:  time.Now(),
	}
	require.NoError(t, db.Create(&session1).Error)

	session2 := models.ScenarioSession{
		ScenarioID: scenarioID,
		UserID:     userID,
		Status:     "active",
		StartedAt:  time.Now(),
	}
	err := db.Create(&session2).Error
	assert.Error(t, err, "should reject duplicate active session for same user+scenario")
}

func TestScenarioSession_DuplicateProvisioningSession_ReturnsError(t *testing.T) {
	db := freshTestDB(t)

	scenarioID := uuid.New()
	userID := "user-1"

	session1 := models.ScenarioSession{
		ScenarioID: scenarioID,
		UserID:     userID,
		Status:     "active",
		StartedAt:  time.Now(),
	}
	require.NoError(t, db.Create(&session1).Error)

	session2 := models.ScenarioSession{
		ScenarioID: scenarioID,
		UserID:     userID,
		Status:     "provisioning",
		StartedAt:  time.Now(),
	}
	err := db.Create(&session2).Error
	assert.Error(t, err, "should reject provisioning session when active session exists")
}

func TestScenarioSession_DifferentUsers_ActiveSessions_Allowed(t *testing.T) {
	db := freshTestDB(t)

	scenarioID := uuid.New()

	session1 := models.ScenarioSession{
		ScenarioID: scenarioID,
		UserID:     "user-1",
		Status:     "active",
		StartedAt:  time.Now(),
	}
	require.NoError(t, db.Create(&session1).Error)

	session2 := models.ScenarioSession{
		ScenarioID: scenarioID,
		UserID:     "user-2",
		Status:     "active",
		StartedAt:  time.Now(),
	}
	err := db.Create(&session2).Error
	assert.NoError(t, err, "different users should be allowed active sessions for same scenario")
}

func TestScenarioSession_CompletedAndActive_Allowed(t *testing.T) {
	db := freshTestDB(t)

	scenarioID := uuid.New()
	userID := "user-1"

	completedSession := models.ScenarioSession{
		ScenarioID: scenarioID,
		UserID:     userID,
		Status:     "completed",
		StartedAt:  time.Now(),
	}
	require.NoError(t, db.Create(&completedSession).Error)

	activeSession := models.ScenarioSession{
		ScenarioID: scenarioID,
		UserID:     userID,
		Status:     "active",
		StartedAt:  time.Now(),
	}
	err := db.Create(&activeSession).Error
	assert.NoError(t, err, "same user should be allowed completed + active sessions")
}

// --- The first step is set up at launch like any other ---
//
// Editor-made scenarios number their steps from 1; seeded ones from 0. Launch
// used to treat "the first step" as "order 0", so a 1-based scenario's first
// flag was never planted and its answer never adopted.

// startFirstStepScenario launches a two-step scenario whose first step has the
// given order, a background script and a file-planted flag, and waits for the
// launch's setup to finish.
func startFirstStepScenario(t *testing.T, firstOrder int, verifySvc *mockVerificationService) (*models.ScenarioSession, *models.ScenarioStep) {
	t.Helper()
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         fmt.Sprintf("first-step-%d", firstOrder),
		Title:        "First Step",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	first := models.ScenarioStep{
		ScenarioID:       scenario.ID,
		Order:            firstOrder,
		Title:            "First",
		BackgroundScript: "echo first",
		HasFlag:          true,
		FlagPath:         "/tmp/first.flag",
	}
	second := models.ScenarioStep{
		ScenarioID: scenario.ID,
		Order:      firstOrder + 1,
		Title:      "Second",
		HasFlag:    true,
		FlagPath:   "/tmp/second.flag",
	}
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)

	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)
	session, err := sessionSvc.StartScenario("student-first", scenario.ID, "terminal-first", "")
	require.NoError(t, err)
	require.Equal(t, "active", waitForSetupDone(t, db, session.ID))

	var stored models.ScenarioSession
	require.NoError(t, db.Preload("Flags").First(&stored, "id = ?", session.ID).Error)
	return &stored, &first
}

func TestStartScenario_OneBasedScenario_DeploysFirstStepFlag(t *testing.T) {
	verifySvc := &mockVerificationService{}
	_, first := startFirstStepScenario(t, 1, verifySvc)

	require.Len(t, verifySvc.pushCalls, 1, "the first step's flag is planted at launch, and only that one")
	assert.Equal(t, "terminal-first", verifySvc.pushCalls[0].sessionID)
	assert.Equal(t, first.FlagPath, verifySvc.pushCalls[0].targetPath)
	assert.Equal(t, "flag{test-student-first}\n", verifySvc.pushCalls[0].content)
}

// A legacy seeded scenario starts at order 0 and must keep its flag.
func TestStartScenario_ZeroBasedScenario_DeploysFirstStepFlag(t *testing.T) {
	verifySvc := &mockVerificationService{}
	_, first := startFirstStepScenario(t, 0, verifySvc)

	require.Len(t, verifySvc.pushCalls, 1, "the first step's flag is planted at launch, and only that one")
	assert.Equal(t, first.FlagPath, verifySvc.pushCalls[0].targetPath)
	assert.Equal(t, "flag{test-student-first}\n", verifySvc.pushCalls[0].content)
}

func TestStartScenario_FirstStepScriptAnswerIsAdopted(t *testing.T) {
	verifySvc := &mockVerificationService{execStdout: "OCF_ANSWER: Tuesday\n"}
	session, first := startFirstStepScenario(t, 1, verifySvc)

	answers := make(map[int]string)
	for _, f := range session.Flags {
		answers[f.StepOrder] = f.ExpectedFlag
	}
	assert.Equal(t, "Tuesday", answers[first.Order],
		"the first step's script chose the answer, so that is what the learner is graded against")
	assert.Equal(t, "flag{test-student-first}", answers[first.Order+1],
		"a later step keeps its generated flag until its own script runs")
	require.Len(t, verifySvc.pushCalls, 1)
	assert.Equal(t, "Tuesday\n", verifySvc.pushCalls[0].content,
		"the planted flag file carries the adopted answer, not the generated token")
}

// A scenario with no scripts at all never reaches the async setup, so its first
// flag is planted on a separate path — which must not assume order 0 either.
func TestStartScenario_ScriptlessOneBasedScenario_DeploysFirstStepFlag(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:         "first-step-scriptless",
		Title:        "First Step Scriptless",
		Machines:     models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04"}),
		FlagsEnabled: true,
		FlagSecret:   "secret",
		CreatedByID:  "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)

	steps := []models.ScenarioStep{
		{ScenarioID: scenario.ID, Order: 1, Title: "First", HasFlag: true, FlagPath: "/tmp/first.flag"},
		{ScenarioID: scenario.ID, Order: 2, Title: "Second", HasFlag: true, FlagPath: "/tmp/second.flag"},
	}
	for i := range steps {
		require.NoError(t, db.Create(&steps[i]).Error)
	}

	verifySvc := &mockVerificationService{}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)
	session, err := sessionSvc.StartScenario("student-first", scenario.ID, "terminal-first", "")
	require.NoError(t, err)
	require.Equal(t, "active", session.Status, "nothing to run, so the run starts active")

	require.Len(t, verifySvc.pushCalls, 1, "the first step's flag is planted at launch, and only that one")
	assert.Equal(t, "terminal-first", verifySvc.pushCalls[0].sessionID)
	assert.Equal(t, "/tmp/first.flag", verifySvc.pushCalls[0].targetPath)
	assert.Equal(t, "flag{test-student-first}\n", verifySvc.pushCalls[0].content)
}

// abandoningVerificationService abandons the run while its first exec — the
// scenario setup script — is running, the way a learner clicking Abandon
// mid-build does.
type abandoningVerificationService struct {
	mockVerificationService
	db *gorm.DB
}

func (m *abandoningVerificationService) ExecInContainer(sessionID string, command []string, env map[string]string, timeout int) (int, string, string, error) {
	if len(m.execCalls) == 0 {
		m.db.Model(&models.ScenarioSession{}).Where("terminal_session_id = ?", sessionID).Update("status", "abandoned")
	}
	return m.mockVerificationService.ExecInContainer(sessionID, command, env, timeout)
}

// A run abandoned mid-build stops being built: nobody is waiting for the rest
// of the world. It is not a failure either — the run stays abandoned and the
// terminal is left to the abandon path — but the build window still closes.
func TestStartScenario_AbandonedMidSetup_StopsBuildingEarly(t *testing.T) {
	db := freshTestDB(t)

	scenario := models.Scenario{
		Name:        "abandoned-mid-setup",
		Title:       "Abandoned Mid Setup",
		Machines:    models.MainMachineOn(&models.MachineTemplate{InstanceType: "ubuntu:22.04", SetupScript: "echo setup"}),
		CreatedByID: "creator-1",
	}
	require.NoError(t, db.Create(&scenario).Error)
	step := models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "First", BackgroundScript: "echo first"}
	require.NoError(t, db.Create(&step).Error)

	verifySvc := &abandoningVerificationService{db: db}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)
	stopped := &terminalCallTracker{}
	sessionSvc.SetTerminalStopFunc(stopped.StopFunc())
	built := &terminalCallTracker{}
	sessionSvc.SetTerminalBuildCompleteFunc(services.TerminalBuildCompleteFunc(built.StopFunc()))

	session, err := sessionSvc.StartScenario("student-abandon", scenario.ID, "terminal-abandon", "")
	require.NoError(t, err)
	require.Equal(t, "provisioning", session.Status)

	require.Eventually(t, func() bool { return built.CallCount() > 0 }, 3*time.Second, 10*time.Millisecond,
		"the build window closes on every exit from the build, an abandoned one included")

	require.Len(t, verifySvc.execCalls, 1, "only the setup script ran; the step's script was never started")
	assert.Equal(t, []string{"/bin/sh", "-c", "set -e\necho setup"}, verifySvc.execCalls[0].command)
	var final models.ScenarioSession
	require.NoError(t, db.First(&final, "id = ?", session.ID).Error)
	assert.Equal(t, "abandoned", final.Status, "an abandoned run is not a failed one")
	assert.Equal(t, 0, stopped.CallCount(), "the abandon path owns the terminal, not the build")
}

// Installing the vocabulary is a script run like any other, so a scenario whose
// only build work is its lexicon is built in the background too — not by an
// exec held inside the launch request.
func TestStartScenario_LexiconOnly_IsBuiltAsynchronously(t *testing.T) {
	db, scenario := lexiconScenario(t)
	step := models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "First"}
	require.NoError(t, db.Create(&step).Error)

	verifySvc := &mockVerificationService{}
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc)

	session, err := sessionSvc.StartScenario("student-lexicon", scenario.ID, "terminal-lexicon-only", "")
	require.NoError(t, err)
	assert.Equal(t, "provisioning", session.Status, "there is a script to run, so the launch returns before it runs")

	require.Equal(t, "active", waitForSetupDone(t, db, session.ID))
	require.Len(t, verifySvc.execCalls, 1)
	assert.Contains(t, strings.Join(verifySvc.execCalls[0].command, " "), "cat > /etc/ocf-lexicon.sh",
		"the vocabulary was installed")
}

// The first step's script builds the level from a bare container, whatever the
// step's number: editor-made scenarios start at 1, seeded ones at 0, and both
// first steps get the initial-setup budget rather than a later step's.
func TestStartScenario_FirstStepGetsTheInitialSetupTimeout(t *testing.T) {
	for _, firstOrder := range []int{0, 1} {
		t.Run(fmt.Sprintf("first order %d", firstOrder), func(t *testing.T) {
			verifySvc := &mockVerificationService{}
			startFirstStepScenario(t, firstOrder, verifySvc)

			require.Len(t, verifySvc.execCalls, 1)
			assert.Equal(t, []string{"/bin/sh", "-c", "set -e\necho first"}, verifySvc.execCalls[0].command)
			assert.Equal(t, 300, verifySvc.execCalls[0].timeout)
		})
	}
}
