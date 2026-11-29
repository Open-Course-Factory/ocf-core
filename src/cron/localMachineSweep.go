package cron

import (
	"time"

	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"gorm.io/gorm"
)

// StartLocalMachineSweepJob ends the local machines whose tab has been away
// for the grace delay or whose time is up, on one replica at a time, then
// closes this replica's tabs of runs ended on the server. Runs every minute
// on every replica: the tabs live in each replica's memory.
func StartLocalMachineSweepJob(db *gorm.DB) {
	end := terminalServices.NewTerminalTrainerService(db).DeleteSession
	agents := services.Agents(db)
	startPodJob("Local machine sweep", time.Minute, func() {
		onOnePod(db, "Local machine sweep", func() {
			services.EndAbandonedLocalMachines(db, services.LocalMachineGrace, end)
		})
		agents.CloseEndedTabs()
	})
}
