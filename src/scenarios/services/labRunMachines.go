package services

import (
	"errors"
	"fmt"

	"gorm.io/gorm"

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
