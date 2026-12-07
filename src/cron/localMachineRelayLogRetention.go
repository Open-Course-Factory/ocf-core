package cron

import (
	"log"
	"time"

	"soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"gorm.io/gorm"
)

// StartLocalMachineRelayLogRetentionJob hard-deletes the relays' connection
// records once they are older than the retention the administrator set in
// Platform Settings (a year by default, the longest the law may ask).
func StartLocalMachineRelayLogRetentionJob(db *gorm.DB) {
	startJob("Local machine relay log retention", 24*time.Hour, func() {
		retention := terminalServices.LocalMachineRelayLogRetention(db)
		result := db.Unscoped().Where("started_at < ?", time.Now().Add(-retention)).Delete(&models.LocalMachineRelayConnection{})
		if result.Error != nil {
			log.Printf("❌ [RELAY LOG RETENTION] Failed to delete records: %v", result.Error)
			return
		}
		if result.RowsAffected > 0 {
			log.Printf("🧹 [RELAY LOG RETENTION] Deleted %d connection records past their %s retention", result.RowsAffected, retention)
		}
	})
}
