package dto

import (
	"testing"

	"soli/formations/src/terminalTrainer/models"
)

// A machine of a lab run names its run and its machine, so a list can group
// the run's machines into one entry; a lone session names neither.
func TestTerminalOutput_NamesTheLabRunAndMachineOfATerminal(t *testing.T) {
	lone := TerminalModelToTerminalOutput(&models.Terminal{})
	if lone.LabRunID != "" || lone.LabMachine != "" {
		t.Errorf("a lone session names no lab run: %+v", lone)
	}
	machine := TerminalModelToTerminalOutput(&models.Terminal{LabRunID: "lab-1", LabMachine: "router"})
	if machine.LabRunID != "lab-1" || machine.LabMachine != "router" {
		t.Errorf("a machine of a lab run names it: %+v", machine)
	}
}
