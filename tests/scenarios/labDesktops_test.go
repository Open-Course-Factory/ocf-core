package scenarios_test

import (
	"fmt"
	"slices"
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

// A template's desktop is a preference: a lab that does not need it runs
// everywhere, whatever its number of machines and of desktops, and opens a
// terminal where no desktop shows. A lab that needs its desktop is refused
// where none can.
func TestRunMachine_Desktops_OnlyALabThatNeedsOneIsRefused(t *testing.T) {
	type place struct {
		machine   string
		desktopOn bool
	}
	browser, server := models.ScenarioMachineLocal, models.ScenarioMachineIncus
	for at, shows := range map[place]bool{{browser, true}: true, {browser, false}: false, {server, true}: false, {server, false}: false} {
		for _, desktops := range []int{0, 1, 2} {
			for _, needs := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s switch=%v others=%d needs=%v", at.machine, at.desktopOn, desktops, needs), func(t *testing.T) {
					db := freshTestDB(t)
					setDesktopSwitches(t, db, true, at.desktopOn)
					lab := labWithDesktops(desktops)
					lab.Machines[0].MachineTemplate.MachineDisplay = models.ScenarioMachineDisplayDesktop
					lab.Machine, lab.NeedsDesktop = at.machine, needs
					require.NoError(t, db.Create(&lab).Error)

					got, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesAllowed}})

					if needs && !shows {
						require.ErrorIs(t, err, services.ErrScenarioNeedsDesktop)
						return
					}
					require.NoError(t, err)
					assert.Equal(t, at.machine, got.Machine)
				})
			}
		}
	}
}

// A server lab that needs its desktop runs for no plan: a browser-only plan
// is told so, not offered a paid plan that would be refused too.
func TestRunMachine_Desktops_NeededOnAServerLabWinsOverThePaidPlanOffer(t *testing.T) {
	db := freshTestDB(t)
	setDesktopSwitches(t, db, true, true)
	lab := labWithDesktops(0)
	lab.Machines[0].MachineTemplate.MachineDisplay = models.ScenarioMachineDisplayDesktop
	lab.Machine, lab.NeedsDesktop = models.ScenarioMachineIncus, true
	require.NoError(t, db.Create(&lab).Error)

	_, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesBrowserOnly}})

	require.ErrorIs(t, err, services.ErrScenarioNeedsDesktop)
}

// The browser shows one desktop: the main machine's first, else the first of
// the lab's order. None with the switch off, none on a server.
func TestShownDesktops_TheMainMachineFirst(t *testing.T) {
	on := services.MachineSwitches{Local: true, Desktop: true}
	both, others := labWithDesktops(2), labWithDesktops(2)
	both.Machines[0].MachineTemplate.MachineDisplay = models.ScenarioMachineDisplayDesktop
	slices.Reverse(others.Machines)

	assert.Equal(t, map[int]bool{0: true}, on.ShownDesktops(both.Machines, models.ScenarioMachineLocal))
	assert.Equal(t, map[int]bool{1: true}, on.ShownDesktops(others.Machines, models.ScenarioMachineLocal), "whatever the order they load in")
	assert.Empty(t, on.ShownDesktops(both.Machines, models.ScenarioMachineIncus))
	assert.Empty(t, services.MachineSwitches{Local: true}.ShownDesktops(both.Machines, models.ScenarioMachineLocal))
	assert.Empty(t, on.ShownDesktops(nil, models.ScenarioMachineLocal))
}

// A lab may have as many workstations as machines: the author is not stopped.
func TestLocalLabRunProblem_SeveralDesktops_None(t *testing.T) {
	_, problem := models.LocalLabRunProblem(models.ScenarioMachineLocal, models.LabNetwork{Machines: labWithDesktops(3).Machines})
	assert.Empty(t, problem)
}
