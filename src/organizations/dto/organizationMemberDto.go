package dto

import (
	"soli/formations/src/organizations/models"
	"time"

	"github.com/google/uuid"
)

// UserSummary contains basic user information (avoids import cycle with auth/dto)
type UserSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	DisplayName string    `json:"display_name"`
	Email       string    `json:"email"`
}

// CreateOrganizationMemberInput represents the input for adding a member to an
// organization. The member is named by user_email; a bare user_id is a platform
// administrator's only (#722). When both are sent, the email decides.
type CreateOrganizationMemberInput struct {
	OrganizationID uuid.UUID                     `json:"organization_id" mapstructure:"organization_id" binding:"required"`
	UserID         string                        `json:"user_id,omitempty" mapstructure:"user_id"`
	UserEmail      string                        `json:"user_email,omitempty" mapstructure:"user_email"`
	Role           models.OrganizationMemberRole `json:"role" mapstructure:"role"`
	Metadata       map[string]any                `json:"metadata,omitempty" mapstructure:"metadata"`
}

// BatchCreateOrganizationMembersInput represents the input for adding multiple members
type BatchCreateOrganizationMembersInput struct {
	UserIDs []string                      `json:"user_ids" mapstructure:"user_ids" binding:"required"`
	Role    models.OrganizationMemberRole `json:"role" mapstructure:"role" binding:"required"`
}

// EditOrganizationMemberInput represents the input for updating an organization member
// All fields are pointers to support partial updates (PATCH)
type EditOrganizationMemberInput struct {
	Role     *models.OrganizationMemberRole `json:"role,omitempty" mapstructure:"role"`
	Metadata *map[string]any        `json:"metadata,omitempty" mapstructure:"metadata"`
}

// OffboardMembersInput selects the members to offboard from an organization
type OffboardMembersInput struct {
	UserIDs []string `json:"user_ids" binding:"required"`
}

// OrganizationMemberOutput represents the output for an organization member
type OrganizationMemberOutput struct {
	ID             uuid.UUID                     `json:"id"`
	OrganizationID uuid.UUID                     `json:"organization_id"`
	UserID         string                        `json:"user_id"`
	Role           models.OrganizationMemberRole `json:"role"`
	InvitedBy      string                        `json:"invited_by,omitempty"`
	JoinedAt       time.Time                     `json:"joined_at"`
	IsActive       bool                          `json:"is_active"`
	Metadata       map[string]any        `json:"metadata,omitempty"`
	CreatedAt      time.Time                     `json:"created_at"`
	UpdatedAt      time.Time                     `json:"updated_at"`

	// Offboarding state (set only for offboarded members). erasure_blocked_reason
	// is computed when the list is built, never stored: it is the reason the
	// erasure would refuse with today (still active elsewhere, still owns groups).
	LeftAt               *time.Time `json:"left_at,omitempty"`
	ScheduledErasureAt   *time.Time `json:"scheduled_erasure_at,omitempty"`
	ErasureBlockedReason string     `json:"erasure_blocked_reason,omitempty"`

	// Optional organization details (loaded via ?include=Organization)
	Organization *OrganizationOutput `json:"organization,omitempty"`

	// Optional user details (loaded via ?include=User - fetched from Casdoor)
	User *UserSummary `json:"user,omitempty"`
}
