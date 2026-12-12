package scenarios_test

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
	ttServices "soli/formations/src/terminalTrainer/services"
)

// startBuiltScenario starts a scenario whose machine has a setup script, so
// its build runs in the background, with buildComplete closing the build
// window and no wait between its tries. It gives the run and the tracker of
// its machine's deletions. labMachines are other machines of its lab run.
func startBuiltScenario(t *testing.T, buildComplete services.TerminalBuildCompleteFunc, labMachines ...string) (*gorm.DB, models.ScenarioSession, *terminalCallTracker) {
	t.Helper()
	db := freshTestDB(t)
	if len(labMachines) > 0 {
		for _, sessionID := range append([]string{"terminal-build"}, labMachines...) {
			require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: sessionID, UserID: "student-build", Name: sessionID,
				State: terminalModels.StateRunning, ExpiresAt: time.Now().Add(time.Hour), UserTerminalKeyID: uuid.New(), LabRunID: "lab-run-1"}).Error)
		}
	}
	scenario := models.Scenario{Name: "build-window", Title: "Build Window", CreatedByID: "creator-1",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s", SetupScript: "apt-get install -y curl"})}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "First"}).Error)
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})
	deleted := &terminalCallTracker{}
	sessionSvc.SetTerminalDeleteFunc(deleted.DeleteFunc())
	sessionSvc.SetTerminalBuildCompleteFunc(buildComplete)
	sessionSvc.SetBuildCompleteRetryDelays([]time.Duration{0, 0})
	session, err := sessionSvc.StartScenario("student-build", scenario.ID, "terminal-build", "")
	require.NoError(t, err)
	return db, *session, deleted
}

// A build window that will not close (tt-backend keeps answering 500) fails
// the run and deletes its machine: a machine never keeps the network it was
// given only to be built, and a failed run is never resumed.
func TestFinishBuild_WindowNeverCloses_RunFailsAndItsMachineIsDeleted(t *testing.T) {
	var tries atomic.Int32
	db, session, deleted := startBuiltScenario(t, func(string) error { tries.Add(1); return errors.New("500") })

	require.Eventually(t, func() bool { return deleted.CallCount() > 0 }, 3*time.Second, 10*time.Millisecond)
	var final models.ScenarioSession
	require.NoError(t, db.First(&final, "id = ?", session.ID).Error)
	assert.EqualValues(t, 3, tries.Load(), "the first try and two retries")
	assert.Equal(t, "setup_failed", final.Status)
	assert.Equal(t, []string{"terminal-build"}, deleted.CalledWith())
}

// On a lab run, a machine whose window stays open takes the whole run down:
// deleting the main machine ends a lab run as a whole.
func TestFinishBuild_ALabMachinesWindowNeverCloses_TheRunEnds(t *testing.T) {
	db, session, deleted := startBuiltScenario(t, func(terminal string) error {
		if terminal == "terminal-router" {
			return errors.New("500")
		}
		return nil
	}, "terminal-router")

	require.Eventually(t, func() bool { return deleted.CallCount() > 0 }, 3*time.Second, 10*time.Millisecond)
	var final models.ScenarioSession
	require.NoError(t, db.First(&final, "id = ?", session.ID).Error)
	assert.Equal(t, "setup_failed", final.Status)
	assert.Equal(t, []string{"terminal-build"}, deleted.CalledWith(), "the run's own terminal, which ends the lab run")
}

// tt-backend's refusal (a 4xx) is final: no retry, the run fails at once.
func TestFinishBuild_TerminalServerRefuses_NoRetry(t *testing.T) {
	var tries atomic.Int32
	db, session, deleted := startBuiltScenario(t, func(string) error {
		tries.Add(1)
		return fmt.Errorf("build-complete failed: %w", ttServices.ErrBuildCompleteRefused)
	})

	require.Eventually(t, func() bool { return deleted.CallCount() > 0 }, 3*time.Second, 10*time.Millisecond)
	var final models.ScenarioSession
	require.NoError(t, db.First(&final, "id = ?", session.ID).Error)
	assert.EqualValues(t, 1, tries.Load())
	assert.Equal(t, "setup_failed", final.Status)
}

// A run with nothing to build closes its window inline: when it stays open,
// the launch answers the failure, not an active run.
func TestFinishBuild_NothingToBuild_WindowStaysOpen_TheLaunchAnswersTheFailure(t *testing.T) {
	db := freshTestDB(t)
	scenario := models.Scenario{Name: "no-scripts", Title: "No Scripts", CreatedByID: "creator-1",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"})}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "First"}).Error)
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})
	deleted := &terminalCallTracker{}
	sessionSvc.SetTerminalDeleteFunc(deleted.DeleteFunc())
	sessionSvc.SetTerminalBuildCompleteFunc(func(string) error { return ttServices.ErrBuildCompleteRefused })

	session, err := sessionSvc.StartScenario("student-inline", scenario.ID, "terminal-inline", "")

	require.NoError(t, err)
	assert.Equal(t, "setup_failed", session.Status)
	var stored models.ScenarioSession
	require.NoError(t, db.First(&stored, "id = ?", session.ID).Error)
	assert.Equal(t, "setup_failed", stored.Status)
	assert.Equal(t, []string{"terminal-inline"}, deleted.CalledWith())
}
