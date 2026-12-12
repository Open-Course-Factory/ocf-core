package dto

import (
	"time"

	"github.com/google/uuid"
)

// UserSettingsOutput represents the full user settings response
type UserSettingsOutput struct {
	ID                   uuid.UUID  `json:"id"`
	UserID               string     `json:"user_id"`
	DefaultLandingPage   string     `json:"default_landing_page"`
	PreferredLanguage    string     `json:"preferred_language"`
	Timezone             string     `json:"timezone"`
	Theme                string     `json:"theme"`
	CompactMode          bool       `json:"compact_mode"`
	EmailNotifications   bool       `json:"email_notifications"`
	DesktopNotifications bool       `json:"desktop_notifications"`
	PasswordLastChanged     *time.Time `json:"password_last_changed,omitempty"`
	TwoFactorEnabled        bool       `json:"two_factor_enabled"`
	RecordingAcknowledgedAt *time.Time `json:"recording_acknowledged_at,omitempty"`
	CreatedAt               time.Time  `json:"created_at"`
	UpdatedAt               time.Time  `json:"updated_at"`
}

// EditUserSettingsInput for partial updates (all fields optional)
// The generic PATCH decodes the body with mapstructure, so every multi-word
// field needs a mapstructure tag matching its json tag (#695).
type EditUserSettingsInput struct {
	DefaultLandingPage      *string    `json:"default_landing_page" mapstructure:"default_landing_page"`
	PreferredLanguage       *string    `json:"preferred_language" mapstructure:"preferred_language"`
	Timezone                *string    `json:"timezone" mapstructure:"timezone"`
	Theme                   *string    `json:"theme" mapstructure:"theme"`
	CompactMode             *bool      `json:"compact_mode" mapstructure:"compact_mode"`
	EmailNotifications      *bool      `json:"email_notifications" mapstructure:"email_notifications"`
	DesktopNotifications    *bool      `json:"desktop_notifications" mapstructure:"desktop_notifications"`
	RecordingAcknowledgedAt *time.Time `json:"recording_acknowledged_at,omitempty" mapstructure:"recording_acknowledged_at"`
}

// ChangePasswordInput for password change endpoint
type ChangePasswordInput struct {
	CurrentPassword string `json:"current_password" binding:"required"`
	NewPassword     string `json:"new_password" binding:"required,min=8"`
	ConfirmPassword string `json:"confirm_password" binding:"required"`
}

// ForceChangePasswordInput for forced password reset (no current password required)
type ForceChangePasswordInput struct {
	NewPassword     string `json:"new_password" binding:"required,min=8"`
	ConfirmPassword string `json:"confirm_password" binding:"required"`
}
