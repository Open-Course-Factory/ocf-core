package services

import (
	"time"

	terminalModels "soli/formations/src/terminalTrainer/models"
	"soli/formations/src/utils"

	"gorm.io/gorm"
)

// LocalMachineGrace is how long a local run's tab may stay away before its
// terminal ends (plan rule 9), so the learner may start another. Reopening the run
// after that rebuilds it.
const LocalMachineGrace = 15 * time.Minute

// SweepLocalMachines does for machines in learners' browsers what tt-backend
// does for containers: it ends a terminal whose tab has been away for grace,
// or whose time is up — on one replica at a time — then closes the tabs this
// replica holds of terminals ended on the server (a trainer's stop, a block,
// an erasure, this sweep), so their machines stop answering. Every replica
// runs it. end ends a terminal the way the platform does.
func SweepLocalMachines(db *gorm.DB, agents *LocalAgents, grace time.Duration, end func(terminalID string) error) {
	onOneReplica(db, "local-machine-sweep", func() { endAbandonedLocalMachines(db, grace, end) })
	agents.closeEnded()
}

// endAbandonedLocalMachines ends the local terminals away for grace or out of time.
func endAbandonedLocalMachines(db *gorm.DB, grace time.Duration, end func(terminalID string) error) {
	var open []terminalModels.Terminal
	if err := db.Where("session_id LIKE ? AND state = ?", terminalModels.LocalSessionIDPrefix+"%", terminalModels.StateRunning).
		Find(&open).Error; err != nil {
		utils.Error("local machine sweep: listing terminals: %v", err)
		return
	}
	now := time.Now()
	for i := range open {
		terminal := &open[i]
		away := awaySince(db, terminal, now)
		gone := !away.IsZero() && now.Sub(away) >= grace
		if terminal.IsLive() && !gone {
			continue
		}
		if err := end(terminal.SessionID); err != nil {
			utils.Error("local machine sweep: ending %s: %v", terminal.SessionID, err)
		}
	}
}

// awaySince returns since when terminal's tab has been away, zero while a
// live replica holds it: since its socket ended, else since its holder's last
// heartbeat (the holder died with it), else — never seen, or seen only by an
// older ocf-core — from now, recorded.
func awaySince(db *gorm.DB, terminal *terminalModels.Terminal, now time.Time) time.Time {
	switch {
	case terminal.LocalAgentHolder(now) != "":
		return time.Time{}
	case terminal.LocalAwaySince != nil:
		return *terminal.LocalAwaySince
	case terminal.LocalAgentSeenAt != nil:
		return *terminal.LocalAgentSeenAt
	}
	if err := db.Model(&terminalModels.Terminal{}).Where("session_id = ? AND local_away_since IS NULL", terminal.SessionID).
		UpdateColumn("local_away_since", now).Error; err != nil {
		utils.Error("local machine sweep: recording %s away: %v", terminal.SessionID, err)
	}
	return now
}

// closeEnded closes the tabs this replica holds, and releases the waits it
// runs, of terminals no longer live.
func (h *LocalAgents) closeEnded() {
	ids := h.localTerminals()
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
	h.releaseWaitsBut(live)
}

// onOneReplica runs fn on one replica at a time, under a PostgreSQL advisory
// lock named name: a replica that cannot take it skips this round. Elsewhere
// (the tests' SQLite) fn just runs.
//
// The transaction holds the lock and nothing else: fn writes through db, so
// it holds no row lock that the writes it triggers would wait on.
func onOneReplica(db *gorm.DB, name string, fn func()) {
	if db.Dialector.Name() != "postgres" {
		fn()
		return
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		var locked bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(hashtext(?))", name).Row().Scan(&locked); err != nil {
			return err
		}
		if locked {
			fn()
		}
		return nil
	})
	if err != nil {
		utils.Error("%s: taking its lock: %v", name, err)
	}
}
