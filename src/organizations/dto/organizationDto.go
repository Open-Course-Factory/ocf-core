package dto

import (
	"time"

	"github.com/google/uuid"
)

// CreateOrganizationInput represents the input for creating a new organization
type CreateOrganizationInput struct {
	Name               string                 `json:"name" mapstructure:"name" binding:"required"`
	DisplayName        string                 `json:"display_name" mapstructure:"display_name" binding:"required"`
	Description        string                 `json:"description,omitempty" mapstructure:"description"`
	SubscriptionPlanID *uuid.UUID             `json:"subscription_plan_id,omitempty" mapstructure:"subscription_plan_id"`
	MaxGroups          int                    `json:"max_groups,omitempty" mapstructure:"max_groups"`
	MaxMembers         int                    `json:"max_members,omitempty" mapstructure:"max_members"`
	Metadata           map[string]any `json:"metadata,omitempty" mapstructure:"metadata"`
}

// EditOrganizationInput represents the input for updating an organization
// All fields are pointers to support partial updates (PATCH)
type EditOrganizationInput struct {
	Name               *string                 `json:"name,omitempty" mapstructure:"name"`
	DisplayName        *string                 `json:"display_name,omitempty" mapstructure:"display_name"`
	Description        *string                 `json:"description,omitempty" mapstructure:"description"`
	SubscriptionPlanID *uuid.UUID              `json:"subscription_plan_id,omitempty" mapstructure:"subscription_plan_id"`
	MaxGroups          *int                    `json:"max_groups,omitempty" mapstructure:"max_groups"`
	MaxMembers         *int                    `json:"max_members,omitempty" mapstructure:"max_members"`
	IsActive           *bool                   `json:"is_active,omitempty" mapstructure:"is_active"`
	IncusUIEnabled     *bool                   `json:"incus_ui_enabled,omitempty" mapstructure:"incus_ui_enabled"`
	Metadata           *map[string]any `json:"metadata,omitempty" mapstructure:"metadata"`
	AllowedBackends    *[]string               `json:"allowed_backends,omitempty" mapstructure:"allowed_backends"`
	DefaultBackend     *string                 `json:"default_backend,omitempty" mapstructure:"default_backend"`

	// RequireServerRuns keeps the learners' runs on the servers
	// (Organization.RequireServerRuns).
	RequireServerRuns *bool `json:"require_server_runs,omitempty" mapstructure:"require_server_runs"`

	// Idle window overrides — nullable. Nil/omitted = inherit global tt-backend default.
	IdleWindowEphemeralSeconds  *int `json:"idle_window_ephemeral_seconds,omitempty" mapstructure:"idle_window_ephemeral_seconds"`
	IdleWindowPersistentSeconds *int `json:"idle_window_persistent_seconds,omitempty" mapstructure:"idle_window_persistent_seconds"`
	IdleWindowHardCapSeconds    *int `json:"idle_window_hard_cap_seconds,omitempty" mapstructure:"idle_window_hard_cap_seconds"`

	// Retention of a departed member's data, in days. Owner-only (enforced by
	// OrganizationRetentionAuthorizationHook); nil/omitted = platform default.
	RetentionDays *int `json:"retention_days,omitempty" mapstructure:"retention_days"`

	// Years a participation report's copy is kept. Owner-only, like RetentionDays;
	// nil/omitted = platform default.
	ReportArchiveYears *int `json:"report_archive_years,omitempty" mapstructure:"report_archive_years"`

	// GB of extra disks the organization's runs may hold at once. Platform
	// administrators only (OrganizationAdminOnlyFieldsHook); 0 = none, -1 puts
	// it back to the platform default.
	ExtraDiskQuotaGB *int `json:"extra_disk_quota_gb,omitempty" mapstructure:"extra_disk_quota_gb"`

	// Printed on participation reports. An empty string clears them.
	Siret                     *string `json:"siret,omitempty" mapstructure:"siret"`
	TrainingDeclarationNumber *string `json:"training_declaration_number,omitempty" mapstructure:"training_declaration_number"`
}

// OrganizationOutput represents the output for an organization
type OrganizationOutput struct {
	ID                 uuid.UUID              `json:"id"`
	Name               string                 `json:"name"`
	DisplayName        string                 `json:"display_name"`
	Description        string                 `json:"description,omitempty"`
	OwnerUserID        string                 `json:"owner_user_id"`
	SubscriptionPlanID *uuid.UUID             `json:"subscription_plan_id,omitempty"`
	IsPersonal         bool                   `json:"is_personal"` // Deprecated: use OrganizationType instead
	OrganizationType   string                 `json:"organization_type"` // 'personal' or 'team'
	MaxGroups          int                    `json:"max_groups"`
	MaxMembers         int                    `json:"max_members"`
	IsActive           bool                   `json:"is_active"`
	IncusUIEnabled     bool                   `json:"incus_ui_enabled"`
	Metadata           map[string]any `json:"metadata,omitempty"`
	AllowedBackends    []string               `json:"allowed_backends"`
	DefaultBackend     string                 `json:"default_backend"`

	RequireServerRuns bool `json:"require_server_runs"`

	// Idle window overrides (nil = inherits global default)
	IdleWindowEphemeralSeconds  *int `json:"idle_window_ephemeral_seconds,omitempty"`
	IdleWindowPersistentSeconds *int `json:"idle_window_persistent_seconds,omitempty"`
	IdleWindowHardCapSeconds    *int `json:"idle_window_hard_cap_seconds,omitempty"`

	// Retention of a departed member's data (nil = platform default)
	RetentionDays *int `json:"retention_days,omitempty"`

	// Years a participation report's copy is kept (nil = platform default)
	ReportArchiveYears *int `json:"report_archive_years,omitempty"`

	// GB of extra disks the organization's runs may hold at once (nil = platform default)
	ExtraDiskQuotaGB *int `json:"extra_disk_quota_gb,omitempty"`

	// Printed on participation reports
	Siret                     string `json:"siret,omitempty"`
	TrainingDeclarationNumber string `json:"training_declaration_number,omitempty"`

	CreatedAt          time.Time              `json:"created_at"`
	UpdatedAt          time.Time              `json:"updated_at"`

	// Optional relations (loaded via ?includes=members,groups)
	Members     *[]OrganizationMemberOutput `json:"members,omitempty"`
	Groups      *[]GroupSummary             `json:"groups,omitempty"`
	GroupCount  *int                        `json:"group_count,omitempty"`
	MemberCount *int                        `json:"member_count,omitempty"`
}

// ConvertToTeamInput represents the input for converting personal org to team
type ConvertToTeamInput struct {
	Name string `json:"name,omitempty" mapstructure:"name"` // Optional new name for the organization
}

// UpdateOrganizationBackendsInput represents the input for updating organization backend assignments
type UpdateOrganizationBackendsInput struct {
	AllowedBackends []string `json:"allowed_backends" binding:"required"`
	DefaultBackend  string   `json:"default_backend"`
}

// GroupSummary represents a simplified group output for organization responses
type GroupSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	DisplayName string    `json:"display_name"`
	MemberCount int       `json:"member_count"`
	// IsActive is derived from the class's archived_at; see groups/dto.GroupOutput.IsActive.
	IsActive bool `json:"is_active"`
}
