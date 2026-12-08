package models

import (
	"time"

	"github.com/google/uuid"
)

// ChallengeMailing is the weekly mail of one challenge, as sent so far: how
// many addresses got it and how many sends failed. It counts and never names:
// the mailing list already says who is on it (RGPD). Hard rows, like
// ChallengeSubscriber.
type ChallengeMailing struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	Number     int       `gorm:"not null;uniqueIndex"`
	StartedAt  time.Time `gorm:"not null"`
	LastSentAt time.Time `gorm:"not null"`
	Recipients int       `gorm:"not null;default:0"`
	// Failed counts the addresses given up on after their last failed attempt,
	// once each; a failure still to be retried is not counted.
	Failed int `gorm:"not null;default:0"`
}

func (ChallengeMailing) TableName() string { return "challenge_mailings" }

func (m ChallengeMailing) GetID() uuid.UUID { return m.ID }
