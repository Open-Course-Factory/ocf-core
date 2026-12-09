package scenarios_test

// A run sends tt-backend its machine's instance kind and extra disks, read
// from the body the fake tt-backend received. A container without disks sends
// neither key: its request is the one every lab sent before.

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
)

func launchMachine(t *testing.T, machine models.MachineTemplate) map[string]any {
	t.Helper()
	db := freshTestDB(t)
	userID := "launch-shape-" + uuid.NewString()
	seedPersistencePlan(t, db, userID, false)
	seedPersistenceUserKey(t, db, userID)
	scenario := &models.Scenario{Name: "shape-" + uuid.NewString(), Title: "Shape", Machines: models.MainMachineOn(&machine), IsPublic: true, CreatedByID: userID}
	require.NoError(t, db.Create(scenario).Error)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 0, Title: "Step 1", StepType: "terminal"}).Error)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := launchScenarioForTest(t, setupPersistenceRouter(t, db, userID), scenario.ID)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return rec.gotBody
}

func TestLaunchScenario_VirtualMachineWithDisks_SendsThem(t *testing.T) {
	body := launchMachine(t, models.MachineTemplate{InstanceType: "M", OsType: "deb", InstanceKind: models.InstanceKindVM,
		Disks: []models.MachineDisk{{Name: "data", SizeGB: 2, Type: "filesystem", Path: "/srv"}}})

	assert.Equal(t, "vm", body["instance_kind"], "body=%v", body)
	assert.Equal(t, []any{map[string]any{"name": "data", "size_gb": float64(2), "type": "filesystem", "path": "/srv"}}, body["disks"])
}

func TestLaunchScenario_PlainContainer_SendsNeither(t *testing.T) {
	body := launchMachine(t, models.MachineTemplate{InstanceType: "M", OsType: "deb"})

	_, kind := body["instance_kind"]
	_, disks := body["disks"]
	assert.False(t, kind, "body=%v", body)
	assert.False(t, disks, "body=%v", body)
}
