package services

import (
	"errors"
	"fmt"
	"maps"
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
// lab run has only its main machine. machine is a name in the lab's CURRENT
// design, as RunLabOf reads it.
func RunMachineTerminal(db *gorm.DB, runTerminalID, machine string) (string, error) {
	if machine == "" {
		return runTerminalID, nil
	}
	terminals, err := RunMachineTerminals(db, runTerminalID)
	if err != nil {
		return "", err
	}
	if _, lone := terminals[""]; lone {
		return runTerminalID, nil
	}
	terminal, ok := terminals[machine]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrRunMachineMissing, machine)
	}
	return terminal, nil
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

// LabPortCable says whether the lab lets its learners rewire, and the kind of
// the switch the cable on that port of that machine plugs into: "" when the
// port has no cable.
func LabPortCable(db *gorm.DB, labID uuid.UUID, machine, port string) (rewiring bool, switchKind string, err error) {
	var lab models.Scenario
	if err := db.Select("id", "allow_rewiring").First(&lab, "id = ?", labID).Error; err != nil {
		return false, "", err
	}
	var kinds []string
	err = db.Model(&models.ScenarioCable{}).
		Joins("JOIN scenario_machines ON scenario_machines.id = scenario_cables.machine_id AND scenario_machines.deleted_at IS NULL").
		Joins("JOIN scenario_switches ON scenario_switches.id = scenario_cables.switch_id AND scenario_switches.deleted_at IS NULL").
		Where("scenario_cables.scenario_id = ? AND scenario_machines.name = ? AND scenario_cables.port = ?", labID, machine, port).
		Pluck("scenario_switches.kind", &kinds).Error
	if err != nil || len(kinds) == 0 {
		return lab.AllowRewiring, "", err
	}
	return lab.AllowRewiring, kinds[0], nil
}

// RunLabOf is the network of the lab run whose terminal is runTerminalID, as
// the learner page draws it; nil for a run that is no lab run, or whose
// terminal row is gone.
//
// The run's machines are those it was started with, but the network drawn is
// the lab's CURRENT design: an author's edit since the launch shows at once,
// and a machine or step it renamed no longer finds its run's machine
// (RunMachineTerminal answers ErrRunMachineMissing). A rebuild starts the
// run on the current design.
func RunLabOf(db *gorm.DB, labID uuid.UUID, runTerminalID string) (*dto.RunLab, error) {
	terminals, err := RunMachineTerminals(db, runTerminalID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil || terminals[""] != "" {
		return nil, err
	}
	var lab models.Scenario
	if err := LabTopologyPreload(db).First(&lab, "id = ?", labID).Error; err != nil {
		return nil, err
	}
	machineNames := map[uuid.UUID]string{}
	switchNames := map[uuid.UUID]string{}
	switchKinds := map[uuid.UUID]string{}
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
		switchKinds[sw.ID] = sw.Kind
		out.Switches = append(out.Switches, dto.RunLabSwitch{Name: sw.Name, Kind: sw.Kind, X: sw.X, Y: sw.Y})
	}
	rows, err := runMachineRows(db, terminals)
	if err != nil {
		return nil, err
	}
	for _, c := range lab.Cables {
		machine := machineNames[c.MachineID]
		row := rows[machine]
		out.Cables = append(out.Cables, dto.RunLabCable{Machine: machine, Port: c.Port,
			Switch: switchNames[c.SwitchID], Vlan: c.Vlan, TaggedVlans: c.TaggedVlans,
			Connected: cableConnected(row, c.Port, switchKinds[c.SwitchID])})
	}
	return out, nil
}

// runMachineRows are the terminal rows of the run's machines, by machine name.
func runMachineRows(db *gorm.DB, terminals map[string]string) (map[string]terminalModels.Terminal, error) {
	var rows []terminalModels.Terminal
	if err := db.Where("session_id IN ?", slices.Collect(maps.Values(terminals))).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load the run's machines: %w", err)
	}
	byMachine := make(map[string]terminalModels.Terminal, len(rows))
	for _, row := range rows {
		byMachine[row.LabMachine] = row
	}
	return byMachine, nil
}

// cableConnected says whether the cable on port of a machine (row) is
// plugged in right now: an internet cable while the machine has the internet
// and no trainer cut it, any other while the learner left it plugged.
func cableConnected(row terminalModels.Terminal, port, switchKind string) bool {
	if switchKind == models.SwitchKindInternet {
		return row.ComposedWithNetwork() && !row.NetworkDisabled
	}
	return row.PortConnected(port)
}

// LabRunMachine is one machine of a lab run and its terminal.
type LabRunMachine struct {
	Name              string `json:"name"`
	TerminalSessionID string `json:"terminal_session_id"`
}

// RunMachinesOf lists, for each run terminal that is a lab run's, the run's
// machines with their terminals, the main one (the run's terminal) first and
// the others by name; in one query, for a dashboard of many runs. A terminal
// that is no lab run's is left out.
func RunMachinesOf(db *gorm.DB, runTerminalIDs []string) (map[string][]LabRunMachine, error) {
	if len(runTerminalIDs) == 0 {
		return map[string][]LabRunMachine{}, nil
	}
	labRuns := db.Model(&terminalModels.Terminal{}).Select("lab_run_id").
		Where("session_id IN ? AND lab_run_id <> ''", runTerminalIDs)
	var machines []terminalModels.Terminal
	if err := db.Select("session_id", "lab_run_id", "lab_machine").Where("lab_run_id IN (?)", labRuns).
		Order("lab_machine").Find(&machines).Error; err != nil {
		return nil, fmt.Errorf("load the runs' machines: %w", err)
	}
	byRun := map[string][]terminalModels.Terminal{}
	runOf := map[string]string{}
	for _, machine := range machines {
		byRun[machine.LabRunID] = append(byRun[machine.LabRunID], machine)
		runOf[machine.SessionID] = machine.LabRunID
	}
	out := map[string][]LabRunMachine{}
	for _, runTerminal := range runTerminalIDs {
		if labRun, ok := runOf[runTerminal]; ok {
			out[runTerminal] = mainMachineFirst(byRun[labRun], runTerminal)
		}
	}
	return out, nil
}

func mainMachineFirst(machines []terminalModels.Terminal, mainTerminal string) []LabRunMachine {
	out := make([]LabRunMachine, 0, len(machines))
	for _, m := range machines {
		entry := LabRunMachine{Name: m.LabMachine, TerminalSessionID: m.SessionID}
		if m.SessionID == mainTerminal {
			out = append([]LabRunMachine{entry}, out...)
			continue
		}
		out = append(out, entry)
	}
	return out
}
