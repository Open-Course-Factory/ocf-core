package models

import (
	"log"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ChallengeSubscriber is an address on the public challenges' mailing list.
//
// RGPD: the legal basis is consent (Art. 6.1.a), proven by the double opt-in:
// ConfirmedAt is set only by following the link mailed to the address. An
// address never confirmed is deleted after a week, unsubscribing deletes the
// row and its results, and no IP address is stored. Rows are hard-deleted:
// no soft delete, so no BaseModel.
type ChallengeSubscriber struct {
	ID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	Email string    `gorm:"type:varchar(320);not null;uniqueIndex"` // lower-cased
	Lang  string    `gorm:"type:varchar(2);not null"`               // fr or en
	// TokenSeed is random. The subscriber's link token is derived from it
	// under the server's key (services.challengeSubscriberToken), so that the
	// weekly mail can carry the link again without the token being stored;
	// TokenHash finds the subscriber from a token.
	TokenSeed string `gorm:"type:varchar(64);not null"`
	TokenHash string `gorm:"type:varchar(64);not null;uniqueIndex"`
	// PendingSessionID is a guest run whose result is kept at the next
	// confirmation.
	PendingSessionID *uuid.UUID `gorm:"type:uuid"`
	ConfirmedAt      *time.Time
	// ConfirmationSentAt is when the address was last mailed its confirmation.
	ConfirmationSentAt *time.Time
	// LastSentNumber is the newest challenge this address was told about, or
	// already knew of when it signed up.
	LastSentNumber int `gorm:"not null;default:0"`
	// WeeklyFailedAttempts is how many times the newest challenge's mail
	// failed to this address, the last one at WeeklyLastFailedAt: retries are
	// spaced and capped (services.SendWeekly). Failures from before the
	// challenge was out were for an older one, and do not count.
	WeeklyFailedAttempts int `gorm:"not null;default:0"`
	WeeklyLastFailedAt   *time.Time
	CreatedAt            time.Time
}

func (ChallengeSubscriber) TableName() string { return "challenge_subscribers" }

// GetID registers the list as an entity without BaseModel: its soft delete
// would keep the addresses this list promises to delete.
func (s ChallengeSubscriber) GetID() uuid.UUID { return s.ID }

// ChallengeSubscriberResult is a run's result kept by a subscriber: a copy,
// because the guest's run itself is purged after a month. One per level of
// each challenge.
type ChallengeSubscriberResult struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey"`
	SubscriberID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_challenge_subscriber_result_level"`
	Number       int       `gorm:"not null;uniqueIndex:idx_challenge_subscriber_result_level"`
	// Level is discovery or expert; the results kept before levels were discovery's.
	Level           string `gorm:"type:varchar(10);not null;default:'discovery';uniqueIndex:idx_challenge_subscriber_result_level"`
	DurationSeconds *int
	HintsUsed       int `gorm:"not null;default:0"`
	Plausible       *bool
	CompletedAt     time.Time `gorm:"not null"`
}

func (ChallengeSubscriberResult) TableName() string { return "challenge_subscriber_results" }

func (r ChallengeSubscriberResult) GetID() uuid.UUID { return r.ID }

// DropSubscriberResultNumberIndex drops the unique index on (subscriber_id,
// number) that allowed one result per challenge: AutoMigrate creates the one
// with the level beside it, but never drops an index on its own.
func DropSubscriberResultNumberIndex(db *gorm.DB) {
	const oldIndex = "idx_challenge_subscriber_result"
	if !db.Migrator().HasIndex(&ChallengeSubscriberResult{}, oldIndex) {
		return
	}
	if err := db.Migrator().DropIndex(&ChallengeSubscriberResult{}, oldIndex); err != nil {
		log.Printf("could not drop the per-challenge index of the kept results: %v", err)
	}
}
