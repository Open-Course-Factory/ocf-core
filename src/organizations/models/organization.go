package models

import (
	config "soli/formations/src/configuration"
	entityManagementModels "soli/formations/src/entityManagement/models"
	groupModels "soli/formations/src/groups/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// OrganizationType defines valid organization types
type OrganizationType string

const (
	OrgTypePersonal OrganizationType = "personal"
	OrgTypeTeam     OrganizationType = "team"
)

// Organization represents a collection of groups and users (company, school, department)
// Default limits for a team organization.
//
// These are the single source: the GORM column defaults below, the entity
// registration and ConvertToTeam all use them. They were three separate
// literals, and the registration disagreed — it created organizations with a
// MaxMembers of 50 while the model and the conversion path used 100, so the limit
// an organization got depended on which endpoint created it (#458).
//
// Struct tags cannot interpolate constants, so the `default:` tags below repeat
// the numbers; the test in tests/organizations pins them to these constants so
// the two cannot drift.
const (
	DefaultTeamMaxGroups  = 250
	DefaultTeamMaxMembers = 100
)

// Limits for a personal organization.
//
// MaxMembers is 1 because a personal workspace is for its owner alone.
// MaxGroups is not a limit at all: groups are refused in personal organizations
// structurally, by GroupPlacementValidationHook, whatever this says (#452).
const (
	PersonalMaxGroups  = 0
	PersonalMaxMembers = 1
)

type Organization struct {
	entityManagementModels.BaseModel
	Name               string           `gorm:"type:varchar(255);not null;index" json:"name"`
	DisplayName        string           `gorm:"type:varchar(255);not null" json:"display_name"`
	Description        string           `gorm:"type:text" json:"description,omitempty"`
	OwnerUserID        string           `gorm:"type:varchar(255);not null;index" json:"owner_user_id"` // Primary owner
	SubscriptionPlanID *uuid.UUID       `gorm:"type:uuid;index" json:"subscription_plan_id,omitempty"` // Organization subscription
	IsPersonal         bool             `gorm:"default:false" json:"is_personal"`                      // Deprecated: use OrganizationType instead
	OrganizationType   OrganizationType `gorm:"type:varchar(20);default:'team';index" json:"organization_type"` // 'personal' or 'team'
	MaxGroups          int              `gorm:"default:250" json:"max_groups"`                                  // Limit for groups in org
	MaxMembers         int              `gorm:"default:100" json:"max_members"`                                 // Limit for total org members
	IsActive           bool             `gorm:"default:true" json:"is_active"`

	// Metadata for custom fields (billing info, settings, etc.)
	Metadata map[string]any `gorm:"type:jsonb" json:"metadata,omitempty"`

	// Recording consent policy: when true, the enrollment contract covers recording consent
	// so the per-session consent dialog is skipped for members of this organization.
	RecordingConsentHandled bool `gorm:"default:false" json:"recording_consent_handled"`

	// Whether org owners/managers can access the Incus infrastructure UI
	IncusUIEnabled bool `gorm:"default:false" json:"incus_ui_enabled"`

	// RequireServerRuns keeps the runs of the organization's learners on the
	// servers, never in their browser, where results are self-reported:
	// launched in it or assigned by it (scenarios' serverRunsRequired).
	RequireServerRuns bool `gorm:"not null;default:false" json:"require_server_runs"`

	// Terminal backend assignment (admin-managed, independent of subscription plan)
	AllowedBackends []string `gorm:"serializer:json" json:"allowed_backends"`            // Backend IDs allowed (empty = all)
	DefaultBackend  string   `gorm:"type:varchar(255);default:''" json:"default_backend"` // Default backend for this org

	// Idle window overrides (org-level overrides for the global tt-backend defaults).
	// All three are nullable: nil means "fall back to the global default configured in
	// tt-backend". Set per-org to extend or shorten the idle policies for ephemeral and
	// persistent sessions, or to bound the absolute lifetime via a hard cap.
	IdleWindowEphemeralSeconds  *int `json:"idle_window_ephemeral_seconds,omitempty"`
	IdleWindowPersistentSeconds *int `json:"idle_window_persistent_seconds,omitempty"`
	IdleWindowHardCapSeconds    *int `json:"idle_window_hard_cap_seconds,omitempty"`

	// How long a departed member's data is kept before erasure. The organization
	// is the data controller and owns this figure; nil means the platform default
	// (config.DefaultRetentionDays). Read it through EffectiveRetentionDays.
	RetentionDays *int `json:"retention_days,omitempty"`

	// How many years a participation report's copy is kept after the training's
	// end. nil means the platform default. Read it through EffectiveReportArchiveYears.
	ReportArchiveYears *int `json:"report_archive_years,omitempty"`

	// GB of extra disks (machine templates' empty disks, created per run) the
	// organization's runs may hold at once. nil means the platform default
	// (config.DefaultExtraDiskQuotaGB); 0 means no extra disks at all, not
	// unlimited. Read it through EffectiveExtraDiskQuotaGB. Platform admins
	// set it (OrganizationAdminOnlyFieldsHook).
	ExtraDiskQuotaGB *int `json:"extra_disk_quota_gb,omitempty"`

	// Printed on participation reports, for an auditor to identify who delivered
	// the training. Free text: the organization declares them, nothing checks them.
	Siret                     string `json:"siret,omitempty"`
	TrainingDeclarationNumber string `json:"training_declaration_number,omitempty"`

	// Relations
	Groups  []groupModels.ClassGroup `gorm:"foreignKey:OrganizationID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"groups,omitempty"`
	Members []OrganizationMember     `gorm:"foreignKey:OrganizationID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"members,omitempty"`
}

// Implement interfaces for entity management system
func (o Organization) GetBaseModel() entityManagementModels.BaseModel {
	return o.BaseModel
}

func (o Organization) GetReferenceObject() string {
	return "Organization"
}

// TableName specifies the table name
func (Organization) TableName() string {
	return "organizations"
}

// GetMemberCount returns the current number of members
func (o *Organization) GetMemberCount() int {
	return len(o.Members)
}

// GetGroupCount returns the current number of groups
func (o *Organization) GetGroupCount() int {
	return len(o.Groups)
}

// HasMember checks if a user is a member of this organization
func (o *Organization) HasMember(userID string) bool {
	for _, member := range o.Members {
		if member.UserID == userID && member.IsActive {
			return true
		}
	}
	return false
}

// IsOwner checks if a user is the owner of this organization
func (o *Organization) IsOwner(userID string) bool {
	return o.OwnerUserID == userID
}

// EffectiveRetentionDays is the single owner of "how long after leaving is a
// member erased": the organization's own figure, else the platform default.
func (o *Organization) EffectiveRetentionDays() int {
	if o.RetentionDays != nil {
		return *o.RetentionDays
	}
	return config.DefaultRetentionDays()
}

// EffectiveReportArchiveYears is the single owner of "how long is a report's copy
// kept". A figure below one year falls back to the default: it would delete
// training evidence on the next run.
func (o *Organization) EffectiveReportArchiveYears() int {
	if o.ReportArchiveYears != nil && *o.ReportArchiveYears >= 1 {
		return *o.ReportArchiveYears
	}
	return config.DefaultReportArchiveYears()
}

// ExtraDiskQuotaPlatformDefault, sent as an organization's extra-disk quota,
// puts it back to the platform default.
const ExtraDiskQuotaPlatformDefault = -1

// EffectiveExtraDiskQuotaGB is the single owner of "how many GB of extra
// disks may this organization's runs hold at once".
func (o *Organization) EffectiveExtraDiskQuotaGB() int {
	if o.ExtraDiskQuotaGB != nil {
		return *o.ExtraDiskQuotaGB
	}
	return config.DefaultExtraDiskQuotaGB()
}

// IsFull checks if the organization has reached its member limit
func (o *Organization) IsFull() bool {
	if o.MaxMembers <= 0 {
		return false // Unlimited
	}
	return o.GetMemberCount() >= o.MaxMembers
}

// HasReachedGroupLimit checks if the organization has reached its group limit
func (o *Organization) HasReachedGroupLimit() bool {
	if o.MaxGroups <= 0 {
		return false // Unlimited
	}
	return o.GetGroupCount() >= o.MaxGroups
}

// BeforeSave GORM hook to keep IsPersonal and OrganizationType in sync
func (o *Organization) BeforeSave(tx *gorm.DB) error {
	// Keep IsPersonal and OrganizationType synchronized
	if o.OrganizationType == OrgTypePersonal {
		o.IsPersonal = true
	} else {
		o.IsPersonal = false
	}

	// Validate organization type
	if o.OrganizationType != OrgTypePersonal && o.OrganizationType != OrgTypeTeam {
		o.OrganizationType = OrgTypeTeam
	}

	return nil
}

// IsPersonalOrg checks if this is a personal organization
func (o *Organization) IsPersonalOrg() bool {
	return o.OrganizationType == OrgTypePersonal
}

// IsTeamOrg checks if this is a team organization
func (o *Organization) IsTeamOrg() bool {
	return o.OrganizationType == OrgTypeTeam
}

// SetOrganizationType sets the organization type and keeps IsPersonal in sync
func (o *Organization) SetOrganizationType(orgType OrganizationType) {
	o.OrganizationType = orgType
	o.IsPersonal = (orgType == OrgTypePersonal)
}
