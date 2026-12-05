package services

import (
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// ErrRunMachineMissing is a step naming a machine its run does not have.
var ErrRunMachineMissing = errors.New("the run has no such machine")

// RunMachineTerminal is the terminal a run's script for machine runs on: the
// run's own terminal (the main machine's) for "" or the main machine's name,
// and in a lab run the terminal of the machine of that name. A run that is no
// lab run has only its main machine.
func RunMachineTerminal(db *gorm.DB, runTerminalID, machine string) (string, error) {
	if machine == "" {
		return runTerminalID, nil
	}
	var main terminalModels.Terminal
	if err := db.Select("lab_run_id", "lab_machine").Where("session_id = ?", runTerminalID).First(&main).Error; err != nil {
		return "", fmt.Errorf("load the run's terminal: %w", err)
	}
	if main.LabRunID == "" || main.LabMachine == machine {
		return runTerminalID, nil
	}
	var sessionIDs []string
	if err := db.Model(&terminalModels.Terminal{}).Where("lab_run_id = ? AND lab_machine = ?", main.LabRunID, machine).
		Pluck("session_id", &sessionIDs).Error; err != nil {
		return "", fmt.Errorf("load machine %s of the run: %w", machine, err)
	}
	if len(sessionIDs) == 0 {
		return "", fmt.Errorf("%w: %s", ErrRunMachineMissing, machine)
	}
	return sessionIDs[0], nil
}

// RunMachineTerminals are the terminals of every machine of the run, by
// machine name, the main one included; a run that is no lab run has its one
// terminal, under "".
func RunMachineTerminals(db *gorm.DB, runTerminalID string) (map[string]string, error) {
	var main terminalModels.Terminal
	if err := db.Select("lab_run_id", "lab_machine").Where("session_id = ?", runTerminalID).First(&main).Error; err != nil {
		return nil, fmt.Errorf("load the run's terminal: %w", err)
	}
	if main.LabRunID == "" {
		return map[string]string{"": runTerminalID}, nil
	}
	var machines []terminalModels.Terminal
	if err := db.Select("session_id", "lab_machine").Where("lab_run_id = ?", main.LabRunID).Find(&machines).Error; err != nil {
		return nil, fmt.Errorf("load the run's machines: %w", err)
	}
	terminals := make(map[string]string, len(machines))
	for _, machine := range machines {
		terminals[machine.LabMachine] = machine.SessionID
	}
	return terminals, nil
}

// LabPortRewirable says whether the lab lets its learners rewire, and whether
// it has a cable on that port of that machine.
func LabPortRewirable(db *gorm.DB, labID uuid.UUID, machine, port string) (allowed, cabled bool, err error) {
	var lab models.Scenario
	if err := db.Select("id", "allow_rewiring").First(&lab, "id = ?", labID).Error; err != nil {
		return false, false, err
	}
	var cables int64
	err = db.Model(&models.ScenarioCable{}).
		Joins("JOIN scenario_machines ON scenario_machines.id = scenario_cables.machine_id AND scenario_machines.deleted_at IS NULL").
		Where("scenario_cables.scenario_id = ? AND scenario_machines.name = ? AND scenario_cables.port = ?", labID, machine, port).
		Count(&cables).Error
	return lab.AllowRewiring, cables > 0, err
}

// RunLabOf is the network of the lab run whose terminal is runTerminalID, as
// the learner page draws it; nil for a run that is no lab run.
func RunLabOf(db *gorm.DB, labID uuid.UUID, runTerminalID string) (*dto.RunLab, error) {
	terminals, err := RunMachineTerminals(db, runTerminalID)
	if err != nil || terminals[""] != "" {
		return nil, err
	}
	var lab models.Scenario
	if err := LabTopologyPreload(db).First(&lab, "id = ?", labID).Error; err != nil {
		return nil, err
	}
	machineNames := map[uuid.UUID]string{}
	switchNames := map[uuid.UUID]string{}
	out := &dto.RunLab{AllowRewiring: lab.AllowRewiring, Machines: []dto.RunLabMachine{}, Switches: []dto.RunLabSwitch{}, Cables: []dto.RunLabCable{}}
	machines := slices.Clone(lab.Machines)
	slices.SortFunc(machines, func(a, b models.ScenarioMachine) int { return a.Order - b.Order })
	for _, m := range machines {
		machineNames[m.ID] = m.Name
		kind := ""
		if m.MachineTemplate != nil {
			kind = m.MachineTemplate.Kind
		}
		out.Machines = append(out.Machines, dto.RunLabMachine{Name: m.Name, Order: m.Order, Kind: kind, X: m.X, Y: m.Y,
			TerminalSessionID: terminals[m.Name]})
	}
	for _, sw := range lab.Switches {
		switchNames[sw.ID] = sw.Name
		out.Switches = append(out.Switches, dto.RunLabSwitch{Name: sw.Name, Kind: sw.Kind, X: sw.X, Y: sw.Y})
	}
	for _, c := range lab.Cables {
		out.Cables = append(out.Cables, dto.RunLabCable{Machine: machineNames[c.MachineID], Port: c.Port,
			Switch: switchNames[c.SwitchID], Vlan: c.Vlan, TaggedVlans: c.TaggedVlans})
	}
	return out, nil
}
