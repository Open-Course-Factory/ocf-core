package scenarios_test

// A run copied from a template build already holds what the setup script
// made: the script never runs twice. Its steps still run, per run.

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

func startLabOnTerminal(t *testing.T, db *gorm.DB, terminalSessionID, templateBuild string) *bgTrackingVerificationService {
	t.Helper()
	lab := models.Scenario{Name: "built-lab", Title: "Built lab", CreatedByID: "creator-1",
		MachineTemplate: &models.MachineTemplate{InstanceType: "s", SetupScript: "echo template-setup"}}
	require.NoError(t, db.Create(&lab).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: lab.ID, Order: 0, Title: "Step 1", BackgroundScript: "echo step-setup"}).Error)
	require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: terminalSessionID, UserID: "student-1",
		State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Hour), TemplateBuild: templateBuild}).Error)

	verifySvc := &bgTrackingVerificationService{}
	session, err := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc).StartScenario("student-1", lab.ID, terminalSessionID, "")
	require.NoError(t, err)
	require.Equal(t, "active", waitForSetupDone(t, db, session.ID))
	return verifySvc
}

func scriptsRun(calls []execCall) string {
	var all []string
	for _, call := range calls {
		all = append(all, strings.Join(call.command, " "))
	}
	return strings.Join(all, "\n")
}

func TestRunFromATemplateBuild_SetupScriptNotRunAgain(t *testing.T) {
	db := freshTestDB(t)
	verifySvc := startLabOnTerminal(t, db, "built-terminal", "0123456789abcdef")

	assert.NotContains(t, scriptsRun(verifySvc.execCalls), "template-setup")
	assert.Contains(t, scriptsRun(verifySvc.execCalls), "step-setup")
}

func TestRunWithoutATemplateBuild_SetupScriptRuns(t *testing.T) {
	db := freshTestDB(t)
	verifySvc := startLabOnTerminal(t, db, "plain-terminal", "")

	assert.Contains(t, scriptsRun(verifySvc.execCalls), "template-setup")
}
