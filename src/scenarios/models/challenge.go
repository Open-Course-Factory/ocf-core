package models

import (
	entityManagementModels "soli/formations/src/entityManagement/models"
	"time"

	"github.com/google/uuid"
)

// Challenge is a public weekly challenge: a scenario anyone may run in their
// browser without an account, from /challenges/:number once PublishAt has passed.
type Challenge struct {
	entityManagementModels.BaseModel
	Number     int       `gorm:"uniqueIndex;not null;check:chk_challenges_number_positive,number > 0" json:"number" mapstructure:"number"`
	ScenarioID uuid.UUID `gorm:"type:uuid;not null;index" json:"scenario_id" mapstructure:"scenario_id"`
	Scenario   Scenario  `gorm:"foreignKey:ScenarioID" json:"-"`
	PublishAt  time.Time `gorm:"not null;index" json:"publish_at" mapstructure:"publish_at"`
	TitleFr    string    `gorm:"type:varchar(200)" json:"title_fr" mapstructure:"title_fr"`
	TitleEn    string    `gorm:"type:varchar(200)" json:"title_en" mapstructure:"title_en"`
	HookFr     string    `gorm:"type:text" json:"hook_fr" mapstructure:"hook_fr"`
	HookEn     string    `gorm:"type:text" json:"hook_en" mapstructure:"hook_en"`
	// EstimatedMinutes is shown on the card; the run's own clock is ReadyAt.
	EstimatedMinutes int    `json:"estimated_minutes" mapstructure:"estimated_minutes"`
	OgImageURL       string `gorm:"type:varchar(500)" json:"og_image_url" mapstructure:"og_image_url"`
	// MinStepSeconds: a step completed sooner than this after the previous
	// mark makes the run implausible (ChallengeTiming). 0 checks nothing.
	MinStepSeconds int `gorm:"default:0" json:"min_step_seconds" mapstructure:"min_step_seconds"`
	// CardBackground is the theme's picture behind the challenge's preview
	// cards, a 1200x630 PNG the challenges repository uploads
	// (PUT /challenges/:id/background). Empty: Labinux's own billboard.
	CardBackground []byte `json:"-" mapstructure:"-"`
	// ExpertScenarioID is the challenge's expert level, nil when it has only
	// the discovery one (ScenarioID). Same story, its own steps and clock.
	ExpertScenarioID       *uuid.UUID `gorm:"type:uuid;index" json:"expert_scenario_id" mapstructure:"expert_scenario_id"`
	ExpertEstimatedMinutes int        `json:"expert_estimated_minutes" mapstructure:"expert_estimated_minutes"`
}

// The levels of a challenge: discovery runs ScenarioID, expert ExpertScenarioID.
const (
	ChallengeLevelDiscovery = "discovery"
	ChallengeLevelExpert    = "expert"
)

// LevelScenarioID is the scenario a level runs; "" is discovery. False for an
// unknown level, or expert on a challenge without one.
func (c *Challenge) LevelScenarioID(level string) (uuid.UUID, bool) {
	switch level {
	case "", ChallengeLevelDiscovery:
		return c.ScenarioID, true
	case ChallengeLevelExpert:
		if c.ExpertScenarioID != nil {
			return *c.ExpertScenarioID, true
		}
	}
	return uuid.Nil, false
}

// LevelOf is the level scenarioID runs in this challenge, "" when neither.
func (c *Challenge) LevelOf(scenarioID uuid.UUID) string {
	switch {
	case scenarioID == c.ScenarioID:
		return ChallengeLevelDiscovery
	case c.ExpertScenarioID != nil && scenarioID == *c.ExpertScenarioID:
		return ChallengeLevelExpert
	}
	return ""
}

func (c Challenge) GetBaseModel() entityManagementModels.BaseModel {
	return c.BaseModel
}

func (c Challenge) GetReferenceObject() string {
	return "Challenge"
}

func (Challenge) TableName() string {
	return "challenges"
}
