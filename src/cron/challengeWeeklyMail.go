package cron

import (
	"errors"
	"log"
	"sync"
	"time"

	emailServices "soli/formations/src/email/services"
	"soli/formations/src/scenarios/services"

	"gorm.io/gorm"
)

// StartChallengeWeeklyMailJob mails each newly published challenge to the
// confirmed subscribers. Hourly, so the mail leaves within the hour of the
// challenge's publish_at (Monday morning); SendWeekly sends each one once.
// Without CHALLENGE_LINK_KEY it says so once and sends nothing.
func StartChallengeWeeklyMailJob(db *gorm.DB) {
	subscriptions := services.NewChallengeSubscriptions(db, emailServices.NewEmailServiceWithDB(db))
	var keyMissingLogged sync.Once
	startJob("Challenge weekly mail", time.Hour, func() {
		err := subscriptions.SendWeekly(time.Now())
		switch {
		case errors.Is(err, services.ErrChallengeLinksDisabled):
			keyMissingLogged.Do(func() { log.Printf("⚠️  [CHALLENGE WEEKLY MAIL] skipped: %v", err) })
		case err != nil:
			log.Printf("❌ [CHALLENGE WEEKLY MAIL] %v", err)
		}
	})
}
