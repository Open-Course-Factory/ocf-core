package services

import (
	"maps"
	"slices"

	"github.com/google/uuid"
	"gorm.io/gorm"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	ttDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// IsLabRun says a lab runs as a lab run on tt-backend (POST /1.0/labs): it has
// more than one machine, or a switch. A lab of one machine on no switch runs
// as the lone session it always did. The lab's machines and switches must be
// loaded.
func IsLabRun(lab *models.Scenario) bool {
	return len(lab.Machines) > 1 || len(lab.Switches) > 0
}

// IsLabRunTerminal is whether terminalSessionID is a machine of a lab run, as
// its row says: a run keeps its shape whatever its lab becomes. An unknown
// terminal is none.
func IsLabRunTerminal(db *gorm.DB, terminalSessionID string) bool {
	var labRunIDs []string
	db.Model(&terminalModels.Terminal{}).Where("session_id = ?", terminalSessionID).Pluck("lab_run_id", &labRunIDs)
	return len(labRunIDs) == 1 && labRunIDs[0] != ""
}

// labMachineView is lab seen from one of its machines: the same lab, with that
// machine as its main one, so everything that builds the main machine's
// session (Resolve, ComposedSessionInput) builds this machine's.
func labMachineView(lab *models.Scenario, machine models.ScenarioMachine) models.Scenario {
	view := *lab
	machine.Order = models.MainMachineOrder
	view.Machines = []models.ScenarioMachine{machine}
	return view
}

// machineProvisioner is how a runtime builds a lab machine, seen as the main
// machine of its view (labMachineView).
type machineProvisioner func(view models.Scenario) (ScenarioProvisioning, error)

// LabRunInput is the lab run of lab for userID: each machine composed as the
// main machine's session is (main is its provisioning, provision the others'), named
// after the machine, with its cables as ports. The internet switch is kept
// only when the plan grants network access: the machines plugged into it then
// hold the network feature, which tt-backend requires. A trainer's cut is
// applied when each machine is prepared (StartLabRun), where it is known.
// The lab's machines (with their templates), switches and cables must be loaded.
func (s *ScenarioProvisioningService) LabRunInput(lab *models.Scenario, main ScenarioProvisioning, provision machineProvisioner,
	userID, terms string, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) (ttDto.LabRunInput, error) {
	internetAllowed := plan != nil && plan.NetworkAccessEnabled
	switchNames := map[uuid.UUID]models.ScenarioSwitch{}
	internetSwitches := map[string]bool{}
	run := ttDto.LabRunInput{Switches: []ttDto.LabRunSwitch{}}
	for _, sw := range lab.Switches {
		switchNames[sw.ID] = sw
		internetSwitches[sw.Name] = sw.Kind == models.SwitchKindInternet
		if sw.Kind != models.SwitchKindInternet || internetAllowed {
			run.Switches = append(run.Switches, ttDto.LabRunSwitch{Name: sw.Name, Kind: sw.Kind})
		}
	}
	machines := slices.Clone(lab.Machines)
	slices.SortFunc(machines, func(a, b models.ScenarioMachine) int { return a.Order - b.Order })
	for _, machine := range machines {
		input, err := s.labMachineSession(lab, machine, main, provision, userID, terms, orgID, plan)
		if err != nil {
			return ttDto.LabRunInput{}, err
		}
		nics := labMachineNICs(lab.Cables, machine.ID, switchNames, internetAllowed)
		if slices.ContainsFunc(nics, func(nic ttDto.LabRunNIC) bool { return internetSwitches[nic.Switch] }) {
			input.Features = maps.Clone(input.Features)
			if input.Features == nil {
				input.Features = map[string]bool{}
			}
			input.Features[networkFeatureKey] = true
		}
		run.Machines = append(run.Machines, ttDto.LabRunMachine{Name: machine.Name, Session: input, NICs: nics})
	}
	return run, nil
}

// labMachineSession is one machine's session request: the main machine's
// provisioning for the main one, provision's for the others.
func (s *ScenarioProvisioningService) labMachineSession(lab *models.Scenario, machine models.ScenarioMachine, main ScenarioProvisioning,
	provision machineProvisioner, userID, terms string, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) (ttDto.CreateComposedSessionInput, error) {
	view := labMachineView(lab, machine)
	provisioning, err := labMachineProvisioning(lab, machine, main, provision)
	if err != nil {
		return ttDto.CreateComposedSessionInput{}, err
	}
	input, err := provisioning.ComposedSessionInput(s.db, userID, &view, terms, orgID, plan)
	if err != nil {
		return input, err
	}
	input.Name += " · " + machine.Name
	input.Hostname = machine.Name
	return input, nil
}

// labMachineProvisioning is how machine is built: main for the main machine,
// provision's for the others.
func labMachineProvisioning(lab *models.Scenario, machine models.ScenarioMachine, main ScenarioProvisioning,
	provision machineProvisioner) (ScenarioProvisioning, error) {
	if machine.Order == models.MainMachineOrder {
		return main, nil
	}
	return provision(labMachineView(lab, machine))
}

// onMainsServer provisions a lab machine on main's server, as a server run's
// machines all are.
func (s *ScenarioProvisioningService) onMainsServer(main ScenarioProvisioning, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) machineProvisioner {
	return func(view models.Scenario) (ScenarioProvisioning, error) {
		return s.Resolve(view, orgID, plan, main.Backend)
	}
}

// RunSizes are the sizes of every machine a run of lab starts, main being its
// main machine's provisioning: main's alone for a lone run.
func (s *ScenarioProvisioningService) RunSizes(lab *models.Scenario, main ScenarioProvisioning,
	orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) ([]string, error) {
	if !IsLabRun(lab) {
		return []string{main.Size}, nil
	}
	sizes := make([]string, 0, len(lab.Machines))
	for _, machine := range lab.Machines {
		provisioning, err := labMachineProvisioning(lab, machine, main, s.onMainsServer(main, orgID, plan))
		if err != nil {
			return nil, err
		}
		sizes = append(sizes, provisioning.Size)
	}
	return sizes, nil
}

// labMachineNICs are the ports of the machine, one per cable; a cable to the
// internet switch only when internet is allowed.
func labMachineNICs(cables []models.ScenarioCable, machineID uuid.UUID, switches map[uuid.UUID]models.ScenarioSwitch, internet bool) []ttDto.LabRunNIC {
	var nics []ttDto.LabRunNIC
	for _, cable := range cables {
		sw, known := switches[cable.SwitchID]
		if cable.MachineID != machineID || !known || (sw.Kind == models.SwitchKindInternet && !internet) {
			continue
		}
		nics = append(nics, ttDto.LabRunNIC{Port: cable.Port, Switch: sw.Name, Vlan: cable.Vlan, TaggedVlans: cable.TaggedVlans})
	}
	return nics
}

// LabTopologyPreload loads what a lab run is built from: the machines with
// their templates and images, the switches, the cables.
func LabTopologyPreload(db *gorm.DB) *gorm.DB {
	return db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").Preload("Switches").Preload("Cables")
}
