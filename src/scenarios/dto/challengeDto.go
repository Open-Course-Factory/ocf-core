package dto

import (
	"time"

	"github.com/google/uuid"
)

type CreateChallengeInput struct {
	Number           int       `json:"number" mapstructure:"number"`
	ScenarioID       uuid.UUID `json:"scenario_id" mapstructure:"scenario_id"`
	PublishAt        time.Time `json:"publish_at" mapstructure:"publish_at"`
	TitleFr          string    `json:"title_fr" mapstructure:"title_fr"`
	TitleEn          string    `json:"title_en" mapstructure:"title_en"`
	HookFr           string    `json:"hook_fr" mapstructure:"hook_fr"`
	HookEn           string    `json:"hook_en" mapstructure:"hook_en"`
	EstimatedMinutes int       `json:"estimated_minutes" mapstructure:"estimated_minutes"`
	OgImageURL       string    `json:"og_image_url" mapstructure:"og_image_url"`
	MinStepSeconds   int       `json:"min_step_seconds" mapstructure:"min_step_seconds"`
}

type EditChallengeInput struct {
	Number           *int       `json:"number,omitempty" mapstructure:"number"`
	ScenarioID       *uuid.UUID `json:"scenario_id,omitempty" mapstructure:"scenario_id"`
	PublishAt        *time.Time `json:"publish_at,omitempty" mapstructure:"publish_at"`
	TitleFr          *string    `json:"title_fr,omitempty" mapstructure:"title_fr"`
	TitleEn          *string    `json:"title_en,omitempty" mapstructure:"title_en"`
	HookFr           *string    `json:"hook_fr,omitempty" mapstructure:"hook_fr"`
	HookEn           *string    `json:"hook_en,omitempty" mapstructure:"hook_en"`
	EstimatedMinutes *int       `json:"estimated_minutes,omitempty" mapstructure:"estimated_minutes"`
	OgImageURL       *string    `json:"og_image_url,omitempty" mapstructure:"og_image_url"`
	MinStepSeconds   *int       `json:"min_step_seconds,omitempty" mapstructure:"min_step_seconds"`
}

// ChallengeOutput is the administrators' view of a challenge.
type ChallengeOutput struct {
	ID uuid.UUID `json:"id"`
	CreateChallengeInput
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PublicChallengeOutput is what anyone may read of a published challenge.
type PublicChallengeOutput struct {
	Number           int       `json:"number"`
	TitleFr          string    `json:"title_fr"`
	TitleEn          string    `json:"title_en"`
	HookFr           string    `json:"hook_fr"`
	HookEn           string    `json:"hook_en"`
	EstimatedMinutes int       `json:"estimated_minutes"`
	OgImageURL       string    `json:"og_image_url"`
	PublishAt        time.Time `json:"publish_at"`
	StepCount        int       `json:"step_count"`
}

type PublicChallengeListOutput struct {
	Challenges    []PublicChallengeOutput `json:"challenges"`
	NextPublishAt *time.Time              `json:"next_publish_at"`
}

// GuestAvailabilityOutput: State is open, busy, full or closed.
type GuestAvailabilityOutput struct {
	State      string `json:"state"`
	Free       int    `json:"free"`
	Cap        int    `json:"cap"`
	RetryAfter int    `json:"retry_after"`
}

type GuestStartOutput struct {
	SessionID string    `json:"session_id"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}
