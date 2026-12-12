package scenarios_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// requireServerRuns is an organization that requires its learners' runs on
// the servers, with learner as a member.
func requireServerRuns(t *testing.T, db *gorm.DB, learner string) uuid.UUID {
	t.Helper()
	orgID := createTestOrg(t, db, "org-owner")
	require.NoError(t, db.Model(&orgModels.Organization{}).Where("id = ?", orgID).Update("require_server_runs", true).Error)
	addOrgMember(t, db, orgID, learner, orgModels.OrgRoleMember)
	return orgID
}

// browserLabFor is a lab of policy machine.
func browserLabFor(t *testing.T, db *gorm.DB, machine string) models.Scenario {
	t.Helper()
	lab := models.Scenario{Name: "servers-" + uuid.NewString()[:8], Title: "Servers", CreatedByID: "author", Machine: machine,
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"})}
	require.NoError(t, db.Create(&lab).Error)
	return lab
}

// An organization that requires server runs keeps its learners off the
// browser: a Local lab is refused with a reason, a By account one runs on a
// server — launched in the organization, or assigned by it.
func TestRunMachine_OrganizationRequiresServerRuns(t *testing.T) {
	plan := &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesByAccountDefault}

	t.Run("launched in it", func(t *testing.T) {
		db := freshTestDB(t)
		switchLocalMachines(t, db, true)
		orgID := requireServerRuns(t, db, "learner-1")
		local := browserLabFor(t, db, models.ScenarioMachineLocal)
		byAccount := browserLabFor(t, db, models.ScenarioMachineByAccount)
		req := services.RunRequest{Plan: plan, UserID: "learner-1", OrgID: &orgID}

		_, err := services.ReadMachineSwitches(db).RunMachine(db, &local, req)
		require.ErrorIs(t, err, services.ErrServerRunsRequired)
		got, err := services.ReadMachineSwitches(db).RunMachine(db, &byAccount, req)
		require.NoError(t, err)
		assert.Equal(t, incus, got.Machine)
	})

	t.Run("assigned by it", func(t *testing.T) {
		db := freshTestDB(t)
		switchLocalMachines(t, db, true)
		orgID := requireServerRuns(t, db, "learner-1")
		local := browserLabFor(t, db, models.ScenarioMachineLocal)
		require.NoError(t, db.Create(&models.ScenarioAssignment{ScenarioID: local.ID, OrganizationID: &orgID, Scope: "org", IsActive: true, CreatedByID: "org-owner"}).Error)

		_, err := services.ReadMachineSwitches(db).RunMachine(db, &local, services.RunRequest{Plan: plan, UserID: "learner-1"})

		require.ErrorIs(t, err, services.ErrServerRunsRequired)
	})

	t.Run("launched in another organization, assigned by it", func(t *testing.T) {
		db := freshTestDB(t)
		switchLocalMachines(t, db, true)
		requiring := requireServerRuns(t, db, "learner-1")
		other := createTestOrg(t, db, "other-owner")
		local := browserLabFor(t, db, models.ScenarioMachineLocal)
		require.NoError(t, db.Create(&models.ScenarioAssignment{ScenarioID: local.ID, OrganizationID: &requiring, Scope: "org", IsActive: true, CreatedByID: "org-owner"}).Error)

		_, err := services.ReadMachineSwitches(db).RunMachine(db, &local, services.RunRequest{Plan: plan, UserID: "learner-1", OrgID: &other})

		require.ErrorIs(t, err, services.ErrServerRunsRequired)
	})

	t.Run("assigned through one of its classes", func(t *testing.T) {
		db := freshTestDB(t)
		switchLocalMachines(t, db, true)
		orgID := requireServerRuns(t, db, "learner-1")
		local := browserLabFor(t, db, models.ScenarioMachineLocal)
		assignToNewClass(t, db, "learner-1", local.ID, &orgID)

		_, err := services.ReadMachineSwitches(db).RunMachine(db, &local, services.RunRequest{Plan: plan, UserID: "learner-1"})

		require.ErrorIs(t, err, services.ErrServerRunsRequired)
	})

	t.Run("another learner, elsewhere", func(t *testing.T) {
		db := freshTestDB(t)
		switchLocalMachines(t, db, true)
		requireServerRuns(t, db, "learner-1")
		local := browserLabFor(t, db, models.ScenarioMachineLocal)

		got, err := services.ReadMachineSwitches(db).RunMachine(db, &local, services.RunRequest{Plan: plan, UserID: "learner-2"})

		require.NoError(t, err)
		assert.Equal(t, models.ScenarioMachineLocal, got.Machine)
	})
}

// The launch answers the refusal with a reason the launcher maps, and starts
// nothing.
func TestLaunchScenario_OrganizationRequiresServerRuns_LocalLabRefused(t *testing.T) {
	db, userID, scenario, rec := localLaunchFixture(t, true, paymentModels.LocalMachinesAllowed, models.ScenarioMachineLocal)
	orgID := requireServerRuns(t, db, userID)
	require.NoError(t, db.Create(&models.ScenarioAssignment{ScenarioID: scenario.ID, OrganizationID: &orgID, Scope: "org", IsActive: true, CreatedByID: "org-owner"}).Error)

	w := launchWithBody(t, db, userID, map[string]any{"scenario_id": scenario.ID.String()})

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, "body=%s", w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "servers_required", body["reason"])
	assert.Equal(t, 0, rec.calls)
}
