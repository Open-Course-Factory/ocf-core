package models

import entityManagementModels "soli/formations/src/entityManagement/models"

// ChallengeEvent is one anonymous count on a public challenge's funnel. It
// outlives the guest runs it counts, so it holds nothing that leads back to a
// person or a run: no address, run, user or user agent, and no owner.
type ChallengeEvent struct {
	entityManagementModels.BaseModel
	ChallengeNumber int    `gorm:"not null;index" json:"challenge_number" mapstructure:"challenge_number"`
	Event           string `gorm:"type:varchar(20);not null" json:"event" mapstructure:"event"`
	Detail          string `gorm:"type:varchar(20);not null;default:''" json:"detail" mapstructure:"detail"`
	Device          string `gorm:"type:varchar(10);not null;default:'unknown'" json:"device" mapstructure:"device"`
	// Level is the run's level on the events the server writes (start, full,
	// ready, finish); '' on the browser's, and on counts older than levels.
	Level string `gorm:"type:varchar(10);not null;default:''" json:"level" mapstructure:"level"`
}

func (e ChallengeEvent) GetBaseModel() entityManagementModels.BaseModel {
	return e.BaseModel
}

func (e ChallengeEvent) GetReferenceObject() string {
	return "ChallengeEvent"
}

func (ChallengeEvent) TableName() string {
	return "challenge_events"
}
