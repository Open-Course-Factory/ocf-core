package scenarios_test

// A machine cabled only to lab switches never gets an address, so
// systemd-networkd-wait-online always times out (120 s) and holds back every
// service ordered after network-online.target. Every script that builds a
// machine masks it before its own commands.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

const maskNetworkWait = "command -v systemctl >/dev/null 2>&1 && systemctl mask --quiet systemd-networkd-wait-online.service >/dev/null 2>&1 || true\n"

// asRun is a build script as a machine runs it: set -e, the network wait
// masked, then the author's commands.
func asRun(body string) string {
	return "set -e\n" + maskNetworkWait + body
}

func TestStartScenario_SetupScriptMasksTheNetworkWaitFirst(t *testing.T) {
	db := freshTestDB(t)
	scenario := models.Scenario{Name: "samba", Title: "Samba", CreatedByID: "creator-1",
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian-13"})}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Title: "Step 1", BackgroundScript: "apt-get install -y samba"}).Error)
	verifySvc := &mockVerificationService{}

	session, err := services.NewScenarioSessionService(db, &mockFlagService{}, verifySvc).StartScenario("student-1", scenario.ID, "test-terminal", "")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		var s models.ScenarioSession
		return db.First(&s, "id = ?", session.ID).Error == nil && s.Status == "active"
	}, 2*time.Second, 10*time.Millisecond)

	require.Len(t, verifySvc.execCalls, 1)
	assert.Equal(t, []string{"/bin/sh", "-c", asRun("apt-get install -y samba")}, verifySvc.execCalls[0].command)
}
