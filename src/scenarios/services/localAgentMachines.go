package services

import (
	"fmt"

	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
	"soli/formations/src/utils"

	"gorm.io/gorm"
)

// agentOf is the terminal whose tab runs terminalID's machine, and the name
// that tab knows the machine by. A machine of a lab run in the browser runs
// in its run's tab, which the run's terminal holds (ScenarioSession), under
// its lab machine name; the run's own machine, and a lone one, under no name.
func (h *LocalAgents) agentOf(terminalID string) (agentTerminal, machine string) {
	if h.db == nil {
		return terminalID, ""
	}
	return agentOf(h.db, terminalID)
}

// TabTerminalOf is the terminal whose tab runs terminalID's machine (agentOf).
func TabTerminalOf(db *gorm.DB, terminalID string) string {
	tabTerminal, _ := agentOf(db, terminalID)
	return tabTerminal
}

func agentOf(db *gorm.DB, terminalID string) (agentTerminal, machine string) {
	var row terminalModels.Terminal
	if err := db.Select("lab_run_id", "lab_machine").Where("session_id = ?", terminalID).First(&row).Error; err != nil || row.LabRunID == "" {
		return terminalID, ""
	}
	var runTerminals []string
	runMachines := db.Model(&terminalModels.Terminal{}).Select("session_id").Where("lab_run_id = ?", row.LabRunID)
	if err := db.Model(&models.ScenarioSession{}).Where("terminal_session_id IN (?)", runMachines).
		Order("created_at DESC").Limit(1).Pluck("terminal_session_id", &runTerminals).Error; err != nil || len(runTerminals) == 0 ||
		runTerminals[0] == terminalID {
		return terminalID, ""
	}
	return runTerminals[0], row.LabMachine
}

// reportConsoleAttach reports the console opening of machine, the run's own
// when "": the terminal of that machine of the run. A name the run has no
// machine for (the tab is untrusted) reports nothing.
func (a *localAgent) reportConsoleAttach(machine string) {
	if machine == "" {
		terminalServices.ReportConsoleAttach(a.terminalID)
		return
	}
	terminals, err := RunMachineTerminals(a.hub.db, a.terminalID)
	if err != nil {
		return
	}
	if terminal, ok := terminals[machine]; ok {
		terminalServices.ReportConsoleAttach(terminal)
	}
}

// TellLabPort tells the tab of runTerminalID's run that the cable on port of
// machine is now connected or not, for its switch to cut or restore it. Best
// effort, in the background: a tab that is away reads the cables from the
// run's info when it comes back.
func (h *LocalAgents) TellLabPort(runTerminalID, machine, port string, connected bool) {
	go func() {
		call, err := h.waitFor(runTerminalID, 0, true)
		if err != nil {
			return
		}
		reply, err := call(agentRequest{Op: "set_port", Machine: machine, Port: port, Connected: &connected}, localReplyGrace)
		if err == nil && reply.Error != "" {
			err = fmt.Errorf("the tab answered: %s", capped(reply.Error, 200))
		}
		if err != nil {
			utils.Warn("could not tell the tab of %s about the cable %s/%s: %v", runTerminalID, machine, port, err)
		}
	}()
}
