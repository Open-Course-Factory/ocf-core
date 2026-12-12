package scenarios_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// startBuiltScenario starts a scenario whose machine has a setup script, so
// its build runs in the background, with buildComplete closing the build
// window and no wait between its tries. It gives the run and the tracker of
// its machine's stops.
func startBuiltScenario(t *testing.T, buildComplete services.TerminalBuildCompleteFunc) (*gorm.DB, models.ScenarioSession, *terminalCallTracker) {
	t.Helper()
	db := freshTestDB(t)
	scenario := models.Scenario{Name: "build-window", Title: "Build Window", CreatedByID: "creator-1",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s", SetupScript: "apt-get install -y curl"})}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "First"}).Error)
	sessionSvc := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{})
	stopped := &terminalCallTracker{}
	sessionSvc.SetTerminalStopFunc(stopped.StopFunc())
	sessionSvc.SetTerminalBuildCompleteFunc(buildComplete)
	sessionSvc.SetBuildCompleteRetryDelays([]time.Duration{0, 0})
	session, err := sessionSvc.StartScenario("student-build", scenario.ID, "terminal-build", "")
	require.NoError(t, err)
	return db, *session, stopped
}

// A build window that will not close (tt-backend keeps answering 500) fails
// the run and stops its machine: a machine never keeps the network it was
// given only to be built.
func TestFinishBuild_WindowNeverCloses_RunFailsAndItsMachineStops(t *testing.T) {
	var tries atomic.Int32
	db, session, stopped := startBuiltScenario(t, func(string) error { tries.Add(1); return errors.New("500") })

	require.Eventually(t, func() bool { return stopped.CallCount() > 0 }, 3*time.Second, 10*time.Millisecond)
	var final models.ScenarioSession
	require.NoError(t, db.First(&final, "id = ?", session.ID).Error)
	assert.EqualValues(t, 3, tries.Load(), "the first try and two retries")
	assert.Equal(t, "setup_failed", final.Status)
	assert.Equal(t, []string{"terminal-build"}, stopped.CalledWith())
}
