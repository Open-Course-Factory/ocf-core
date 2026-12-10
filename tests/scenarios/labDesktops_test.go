package scenarios_test

import (
	"testing"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// labWithDesktops is a Local lab of a terminal main machine and, after it,
// desktops desktop workstations.
func labWithDesktops(desktops int) models.Scenario {
	lab := models.Scenario{Name: "desks", Title: "Desks", IsPublic: true, CreatedByID: "desk-author", Machine: models.ScenarioMachineLocal,
		Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian", MachineDisplay: models.ScenarioMachineDisplayTerminal})}
	for i := range desktops {
		lab.Machines = append(lab.Machines, models.ScenarioMachine{Name: "desk" + string(rune('a'+i)), Order: i + 1,
			MachineTemplate: &models.MachineTemplate{InstanceType: "debian", MachineDisplay: models.ScenarioMachineDisplayDesktop}})
	}
	return lab
}

// A desktop workstation is an ordinary machine of a lab: any machine, not
// only the main one, may show a desktop where the runtime shows one.
func TestRunMachine_ALabWithADesktopWorkstation_RunsInTheBrowser(t *testing.T) {
	db := freshTestDB(t)
	setDesktopSwitches(t, db, true, true)
	lab := labWithDesktops(1)
	require.NoError(t, db.Create(&lab).Error)

	got, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}})

	require.NoError(t, err)
	assert.Equal(t, models.ScenarioMachineLocal, got.Machine)
}

// The desktop switch gates a desktop on any machine of the lab.
func TestRunMachine_DesktopOff_RefusesALabWithADesktopWorkstation(t *testing.T) {
	db := freshTestDB(t)
	setDesktopSwitches(t, db, true, false)
	lab := labWithDesktops(1)
	require.NoError(t, db.Create(&lab).Error)

	_, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}})

	require.ErrorIs(t, err, services.ErrScenarioNeedsDesktop)
}

// The page holds one desktop: a lab of two has no runtime to run on.
func TestRunMachine_TwoDesktops_Refused(t *testing.T) {
	db := freshTestDB(t)
	setDesktopSwitches(t, db, true, true)
	lab := labWithDesktops(2)
	require.NoError(t, db.Create(&lab).Error)

	_, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}})

	require.ErrorIs(t, err, services.ErrScenarioNeedsDesktop)
}

// The servers show no desktop yet: a desktop lab that would go there is
// refused, By account included.
func TestRunMachine_ADesktopLabGoingToAServer_Refused(t *testing.T) {
	db := freshTestDB(t)
	setDesktopSwitches(t, db, true, true)
	lab := labWithDesktops(1)
	lab.Machine = models.ScenarioMachineIncus
	require.NoError(t, db.Create(&lab).Error)

	_, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}})

	require.ErrorIs(t, err, services.ErrScenarioNeedsDesktop)
}

// A lab of one machine keeps running on a server as it always has, whatever
// its display: the learner gets its terminal.
func TestRunMachine_ALoneDesktopMachineGoingToAServer_StillRuns(t *testing.T) {
	for _, machine := range []string{models.ScenarioMachineIncus, models.ScenarioMachineByAccount} {
		db := freshTestDB(t)
		setDesktopSwitches(t, db, true, true)
		desktop, _ := seedDesktopAndTerminalScenarios(t, db)
		desktop.Machine = machine

		got, err := services.ReadMachineSwitches(db).RunMachine(db, &desktop, services.RunRequest{Assigned: true,
			Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}})

		require.NoError(t, err, machine)
		assert.Equal(t, models.ScenarioMachineIncus, got.Machine, machine)
	}
}

// The author is told when a Local lab asks for more desktops than the page
// shows.
func TestLocalLabRunProblem_MoreDesktopsThanThePageShows(t *testing.T) {
	two := labWithDesktops(2)
	assert.Contains(t, models.LocalLabRunProblem(models.ScenarioMachineLocal, models.LabNetwork{Machines: two.Machines}), "desktop")
	one := labWithDesktops(1)
	assert.Empty(t, models.LocalLabRunProblem(models.ScenarioMachineLocal, models.LabNetwork{Machines: one.Machines}))
}
