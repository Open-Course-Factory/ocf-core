package cron

import (
	"log"
	"time"

	"soli/formations/src/scenarios/services"

	"gorm.io/gorm"
)

// StartGuestRunPurgeJob deletes the runs of public challenges' guests once
// past their retention, and the mailing-list addresses never confirmed.
// Runs every hour.
func StartGuestRunPurgeJob(db *gorm.DB) {
	startJob("Guest run purge", time.Hour, func() {
		if err := services.PurgeGuestRuns(db, time.Now().Add(-services.GuestRunRetention)); err != nil {
			log.Printf("❌ [GUEST RUN PURGE] %v", err)
		}
		if err := services.PurgeUnconfirmedChallengeSubscribers(db, time.Now().Add(-services.UnconfirmedSubscriberRetention)); err != nil {
			log.Printf("❌ [GUEST RUN PURGE] %v", err)
		}
	})
}
