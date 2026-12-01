package models

import "time"

// ChallengeEvent is one anonymous count on a public challenge's funnel. It
// outlives the guest runs it counts, so it holds nothing that leads back to a
// person or a run: no address, run, user or user agent.
type ChallengeEvent struct {
	ID              int64     `gorm:"primaryKey"`
	ChallengeNumber int       `gorm:"not null;index"`
	Event           string    `gorm:"type:varchar(20);not null"`
	Detail          string    `gorm:"type:varchar(20);not null;default:''"`
	Device          string    `gorm:"type:varchar(10);not null;default:'unknown'"`
	CreatedAt       time.Time `gorm:"not null;index"`
}

func (ChallengeEvent) TableName() string {
	return "challenge_events"
}
