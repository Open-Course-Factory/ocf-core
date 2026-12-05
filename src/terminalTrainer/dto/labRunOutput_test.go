package dto

import (
	"testing"

	"soli/formations/src/terminalTrainer/models"
)

// A machine of a lab run says so: it cannot be paused, only ended with its lab.
func TestTerminalOutput_SaysWhenTheTerminalIsAMachineOfALabRun(t *testing.T) {
	if TerminalModelToTerminalOutput(&models.Terminal{}).LabRun {
		t.Error("a lone session is no lab run")
	}
	if !TerminalModelToTerminalOutput(&models.Terminal{LabRunID: "lab-1"}).LabRun {
		t.Error("a machine of a lab run says so")
	}
}
