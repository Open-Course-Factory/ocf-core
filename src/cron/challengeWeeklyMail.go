package cron

import (
	"log"
	"time"

	emailServices "soli/formations/src/email/services"
	"soli/formations/src/scenarios/services"

	"gorm.io/gorm"
)

// StartChallengeWeeklyMailJob mails each newly published challenge to the
// confirmed subscribers. Hourly, so the mail leaves within the hour of the
// challenge's publish_at (Monday morning); SendWeekly sends each one once.
func StartChallengeWeeklyMailJob(db *gorm.DB) {
	subscriptions := services.NewChallengeSubscriptions(db, emailServices.NewEmailServiceWithDB(db))
	startJob("Challenge weekly mail", time.Hour, func() {
		if err := subscriptions.SendWeekly(time.Now()); err != nil {
			log.Printf("❌ [CHALLENGE WEEKLY MAIL] %v", err)
		}
	})
}
