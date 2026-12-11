package cron

import (
	"log"
	"time"

	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"gorm.io/gorm"
)

// StartScenarioSessionCleanupJob starts a background job that releases scenario
// sessions no learner can act on any more: zombies whose terminal has
// expired/stopped/disappeared, and machine template boots whose setup was
// interrupted, every 5 minutes; the builds that were interrupted
// (sweepInterruptedBuilds), every 30 seconds. Both once at boot.
func StartScenarioSessionCleanupJob(db *gorm.DB) {
	terminalService := terminalServices.NewTerminalTrainerService(db)
	// Started on its own goroutine, unlike the other jobs: its first pass
	// syncs terminals over HTTP, and startJob runs that pass before returning
	// — at boot, before the server listens — so a slow tt-backend would hold
	// the whole API down.
	go startJob("Scenario session cleanup", 5*time.Minute, func() { sweepScenarioSessions(db, terminalService) })
	// On its own, and often: a learner is waiting on each of these runs, and
	// the sweep above can take a while.
	go startJob("Interrupted lab builds", 30*time.Second, func() { sweepInterruptedBuilds(db, terminalService) })
}

// sweepInterruptedBuilds ends the builds that died with their process: a
// rebuild goes back to its learner, any other is marked failed.
func sweepInterruptedBuilds(db *gorm.DB, terminalService terminalServices.TerminalTrainerService) {
	releaseStalledReplays(db, terminalService)
	cleanupStuckProvisioningSessions(db)
}

func sweepScenarioSessions(db *gorm.DB, terminalService terminalServices.TerminalTrainerService) {
	cleanupZombieScenarioSessions(db, terminalService)
	failStalledTemplateBoots(db)
}

func failStalledTemplateBoots(db *gorm.DB) {
	failed, err := services.FailStalledTemplateBoots(db)
	if err != nil {
		log.Printf("❌ [SCENARIO CLEANUP] Failed to write off stalled machine template boots: %v", err)
	}
	if failed > 0 {
		log.Printf("🧹 [SCENARIO CLEANUP] Wrote off %d machine template boots whose setup was interrupted", failed)
	}
}

func releaseStalledReplays(db *gorm.DB, terminalService terminalServices.TerminalTrainerService) {
	halfBuilt, err := services.ReleaseStalledReplays(db)
	if err != nil {
		log.Printf("❌ [SCENARIO CLEANUP] Failed to release stalled replays: %v", err)
	}
	for _, terminalID := range halfBuilt {
		if err := terminalService.DeleteSession(terminalID); err != nil {
			log.Printf("❌ [SCENARIO CLEANUP] Failed to delete the half-built terminal %s of a stalled replay: %v", terminalID, err)
		}
	}
	if len(halfBuilt) > 0 {
		log.Printf("🧹 [SCENARIO CLEANUP] Released %d stalled scenario replays", len(halfBuilt))
	}
}

func cleanupZombieScenarioSessions(db *gorm.DB, terminalService terminalServices.TerminalTrainerService) {
	// Sync first, so the sweep sees whether tt-backend still keeps the
	// container of each auto-stopped persistent terminal.
	owners, err := services.OwnersToSyncBeforeSweep(db)
	if err != nil {
		// Not fatal: the sweep still spares these runs until a pass can sync.
		log.Printf("❌ [SCENARIO CLEANUP] Failed to list owners to sync: %v", err)
	}
	for _, userID := range owners {
		if _, err := terminalService.SyncUserSessions(userID); err != nil {
			log.Printf("❌ [SCENARIO CLEANUP] Failed to sync terminals of user %s: %v", userID, err)
		}
	}

	count, err := services.CleanupZombieScenarioSessions(db)
	if err != nil {
		log.Printf("❌ [SCENARIO CLEANUP] Failed to cleanup zombie sessions: %v", err)
		return
	}

	if count > 0 {
		log.Printf("🧹 [SCENARIO CLEANUP] Abandoned %d zombie scenario sessions", count)
	}
}

func cleanupStuckProvisioningSessions(db *gorm.DB) {
	count, err := services.CleanupStuckProvisioningSessions(db)
	if err != nil {
		log.Printf("❌ [SCENARIO CLEANUP] Failed to cleanup stuck provisioning sessions: %v", err)
		return
	}

	if count > 0 {
		log.Printf("🧹 [SCENARIO CLEANUP] Released %d sessions stuck in provisioning", count)
	}
}
