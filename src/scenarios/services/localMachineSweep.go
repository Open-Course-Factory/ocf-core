package services

import (
	"time"

	"soli/formations/src/auth/casdoor"
	terminalModels "soli/formations/src/terminalTrainer/models"
	"soli/formations/src/utils"

	"gorm.io/gorm"
)

// LocalMachineGrace is how long a local run's tab may stay away before its
// terminal ends (plan rule 9), so the learner may start another. Reopening the run
// after that rebuilds it.
const LocalMachineGrace = 15 * time.Minute

// GuestAwayGrace is how long a guest's machine may wait for its tab to come
// back after a short drop: the challenge page never resumes a run (a reload
// starts a new one), so a tab gone longer must not hold the guest cap for a
// whole LocalMachineGrace. One that never connected gets localBootWait: it may
// still be starting the machine.
const GuestAwayGrace = 2 * time.Minute

// EndAbandonedLocalMachines does for machines in learners' browsers what
// tt-backend does for containers: it ends a terminal whose tab has been away
// for grace, or whose time is up. One replica at a time runs it (cron). end
// ends a terminal the way the platform does.
func EndAbandonedLocalMachines(db *gorm.DB, grace time.Duration, end func(terminalID string) error) {
	var open []terminalModels.Terminal
	if err := db.Where("session_id LIKE ? AND state = ?", terminalModels.LocalSessionIDPrefix+"%", terminalModels.StateRunning).
		Find(&open).Error; err != nil {
		utils.Error("local machine sweep: listing terminals: %v", err)
		return
	}
	now := time.Now()
	for i := range open {
		terminal := &open[i]
		// A machine of a lab run has no tab of its own: its run's tab, on the
		// run's terminal, is judged, and ending that terminal ends the run.
		if runTerminal, _ := agentOf(db, terminal.SessionID); runTerminal != terminal.SessionID {
			continue
		}
		if terminal.IsLive() && !awayFor(terminal, awayGraceOf(terminal, grace), now) {
			continue
		}
		if err := end(terminal.SessionID); err != nil {
			utils.Error("local machine sweep: ending %s: %v", terminal.SessionID, err)
		}
	}
}

// awayFor reports whether terminal's tab has been away for grace: no live
// replica holds it, and it was last seen — its socket ended, or its holder's
// last heartbeat — grace ago, or created then if it never connected.
func awayFor(terminal *terminalModels.Terminal, grace time.Duration, now time.Time) bool {
	if terminal.LocalAgentHolder(now) != "" {
		return false
	}
	lastSeen := terminal.CreatedAt
	if terminal.LocalAgentSeenAt != nil {
		lastSeen = *terminal.LocalAgentSeenAt
	}
	return now.Sub(lastSeen) >= grace
}

// awayGraceOf is how long terminal's tab may be away: grace, or for a guest's
// machine at most GuestAwayGrace, localBootWait until it first connects.
func awayGraceOf(terminal *terminalModels.Terminal, grace time.Duration) time.Duration {
	if !casdoor.IsGuestUserID(terminal.UserID) {
		return grace
	}
	if terminal.LocalAgentSeenAt == nil {
		return min(grace, localBootWait)
	}
	return min(grace, GuestAwayGrace)
}

// CloseEndedTabs closes the tabs this replica holds of terminals ended on the
// server (a trainer's stop, a block, an erasure, EndAbandonedLocalMachines),
// so their machines stop answering. Every replica runs it, for its own tabs.
func (h *LocalAgents) CloseEndedTabs() {
	ids := h.heldTerminals()
	if len(ids) == 0 {
		return
	}
	var rows []terminalModels.Terminal
	if err := h.db.Where("session_id IN ?", ids).Find(&rows).Error; err != nil {
		utils.Error("local machine sweep: reading the terminals of this replica's tabs: %v", err)
		return
	}
	live := map[string]bool{}
	for i := range rows {
		live[rows[i].SessionID] = rows[i].IsLive()
	}
	for _, terminalID := range ids {
		if !live[terminalID] {
			h.Close(terminalID, AgentCloseEnded, "this run's machine has ended")
		}
	}
}
