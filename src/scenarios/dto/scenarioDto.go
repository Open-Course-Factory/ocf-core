package dto

import (
	"time"

	"github.com/google/uuid"
)

// CreateScenarioInput - DTO for creating a new scenario
type CreateScenarioInput struct {
	Name           string     `json:"name" mapstructure:"name" binding:"required"`
	Title          string     `json:"title" mapstructure:"title" binding:"required"`
	Description    string     `json:"description,omitempty" mapstructure:"description"`
	Difficulty     string     `json:"difficulty,omitempty" mapstructure:"difficulty" binding:"omitempty,oneof=beginner intermediate advanced"`
	EstimatedTimeMinutes int  `json:"estimated_time_minutes,omitempty" mapstructure:"estimated_time_minutes"`
	InstanceType   string     `json:"instance_type" mapstructure:"instance_type" binding:"required"`
	Hostname       string     `json:"hostname,omitempty" mapstructure:"hostname" binding:"omitempty,max=63"`
	ShellPrompt    string     `json:"shell_prompt,omitempty" mapstructure:"shell_prompt"`
	OsType           string     `json:"os_type,omitempty" mapstructure:"os_type" binding:"omitempty,oneof=deb rpm apk pacman"`
	RequiredFeatures string     `json:"required_features,omitempty" mapstructure:"required_features"`
	SourceType       string     `json:"source_type,omitempty" mapstructure:"source_type" binding:"omitempty,oneof=git upload builtin"`
	GitRepository  string     `json:"git_repository,omitempty" mapstructure:"git_repository"`
	GitBranch      string     `json:"git_branch,omitempty" mapstructure:"git_branch"`
	SourcePath     string     `json:"source_path,omitempty" mapstructure:"source_path"`
	FlagsEnabled     bool       `json:"flags_enabled,omitempty" mapstructure:"flags_enabled"`
	AllowedFlagPaths string     `json:"allowed_flag_paths,omitempty" mapstructure:"allowed_flag_paths"`
	CrashTraps     bool       `json:"crash_traps,omitempty" mapstructure:"crash_traps"`
	PortExposureAllowed bool  `json:"port_exposure_allowed,omitempty" mapstructure:"port_exposure_allowed"`
	Kind           string     `json:"kind,omitempty" mapstructure:"kind"`
	TagKeys        []string   `json:"tag_keys,omitempty" mapstructure:"tag_keys"`
	AllowRewiring       bool  `json:"allow_rewiring,omitempty" mapstructure:"allow_rewiring"`
	NeedsDesktop        bool  `json:"needs_desktop,omitempty" mapstructure:"needs_desktop"`
	Machine        string     `json:"machine,omitempty" mapstructure:"machine"`
	MachineApps    string     `json:"machine_apps,omitempty" mapstructure:"machine_apps"`
	MachineDisplay string     `json:"machine_display,omitempty" mapstructure:"machine_display"`
	MachineBoot    string     `json:"machine_boot,omitempty" mapstructure:"machine_boot"`
	MachineNetwork bool       `json:"machine_network,omitempty" mapstructure:"machine_network"`
	DefaultLocale  string     `json:"default_locale,omitempty" mapstructure:"default_locale"`
	Locales        string     `json:"locales,omitempty" mapstructure:"locales"`
	Objectives     string     `json:"objectives,omitempty" mapstructure:"objectives" binding:"omitempty,max=5000"`
	Prerequisites  string     `json:"prerequisites,omitempty" mapstructure:"prerequisites" binding:"omitempty,max=5000"`
	IntroText      string     `json:"intro_text,omitempty" mapstructure:"intro_text"`
	FinishText     string     `json:"finish_text,omitempty" mapstructure:"finish_text"`
	OrganizationID *uuid.UUID `json:"organization_id,omitempty" mapstructure:"organization_id"`
	IsPublic       bool       `json:"is_public,omitempty" mapstructure:"is_public"`
	SetupScript    string     `json:"setup_script,omitempty" mapstructure:"setup_script"`
}

// EditScenarioInput - DTO for editing a scenario (partial updates)
// All fields are pointers to support PATCH semantics
type EditScenarioInput struct {
	Name           *string    `json:"name,omitempty" mapstructure:"name"`
	Title          *string    `json:"title,omitempty" mapstructure:"title"`
	Description    *string    `json:"description,omitempty" mapstructure:"description"`
	Difficulty     *string    `json:"difficulty,omitempty" mapstructure:"difficulty" binding:"omitempty,oneof=beginner intermediate advanced"`
	EstimatedTimeMinutes *int  `json:"estimated_time_minutes,omitempty" mapstructure:"estimated_time_minutes"`
	InstanceType   *string    `json:"instance_type,omitempty" mapstructure:"instance_type"`
	Hostname       *string    `json:"hostname,omitempty" mapstructure:"hostname" binding:"omitempty,max=63"`
	ShellPrompt    *string    `json:"shell_prompt,omitempty" mapstructure:"shell_prompt"`
	OsType           *string    `json:"os_type,omitempty" mapstructure:"os_type" binding:"omitempty,oneof=deb rpm apk pacman"`
	RequiredFeatures *string    `json:"required_features,omitempty" mapstructure:"required_features"`
	SourceType       *string    `json:"source_type,omitempty" mapstructure:"source_type" binding:"omitempty,oneof=git upload builtin"`
	GitRepository  *string    `json:"git_repository,omitempty" mapstructure:"git_repository"`
	GitBranch      *string    `json:"git_branch,omitempty" mapstructure:"git_branch"`
	SourcePath     *string    `json:"source_path,omitempty" mapstructure:"source_path"`
	FlagsEnabled     *bool      `json:"flags_enabled,omitempty" mapstructure:"flags_enabled"`
	AllowedFlagPaths *string    `json:"allowed_flag_paths,omitempty" mapstructure:"allowed_flag_paths"`
	CrashTraps     *bool      `json:"crash_traps,omitempty" mapstructure:"crash_traps"`
	PortExposureAllowed *bool `json:"port_exposure_allowed,omitempty" mapstructure:"port_exposure_allowed"`
	Kind           *string    `json:"kind,omitempty" mapstructure:"kind"`
	TagKeys        *[]string  `json:"tag_keys,omitempty" mapstructure:"tag_keys"`
	AllowRewiring       *bool `json:"allow_rewiring,omitempty" mapstructure:"allow_rewiring"`
	NeedsDesktop        *bool `json:"needs_desktop,omitempty" mapstructure:"needs_desktop"`
	Machine        *string    `json:"machine,omitempty" mapstructure:"machine"`
	MachineApps    *string    `json:"machine_apps,omitempty" mapstructure:"machine_apps"`
	MachineDisplay *string    `json:"machine_display,omitempty" mapstructure:"machine_display"`
	MachineBoot    *string    `json:"machine_boot,omitempty" mapstructure:"machine_boot"`
	MachineNetwork *bool      `json:"machine_network,omitempty" mapstructure:"machine_network"`
	DefaultLocale  *string    `json:"default_locale,omitempty" mapstructure:"default_locale"`
	Locales        *string    `json:"locales,omitempty" mapstructure:"locales"`
	Objectives     *string    `json:"objectives,omitempty" mapstructure:"objectives" binding:"omitempty,max=5000"`
	Prerequisites  *string    `json:"prerequisites,omitempty" mapstructure:"prerequisites" binding:"omitempty,max=5000"`
	IntroText      *string    `json:"intro_text,omitempty" mapstructure:"intro_text"`
	FinishText     *string    `json:"finish_text,omitempty" mapstructure:"finish_text"`
	OrganizationID *uuid.UUID `json:"organization_id,omitempty" mapstructure:"organization_id"`
	IsPublic       *bool      `json:"is_public,omitempty" mapstructure:"is_public"`
	SetupScript    *string    `json:"setup_script,omitempty" mapstructure:"setup_script"`
	// MachineTemplateID points the lab at another machine template, one its
	// author can read.
	MachineTemplateID *uuid.UUID `json:"machine_template_id,omitempty" mapstructure:"machine_template_id"`
}

// ScenarioOutput - DTO for scenario responses
type ScenarioOutput struct {
	ID             uuid.UUID          `json:"id"`
	Name           string             `json:"name"`
	Title          string             `json:"title"`
	Description    string             `json:"description,omitempty"`
	Difficulty     string             `json:"difficulty"`
	EstimatedTimeMinutes int        `json:"estimated_time_minutes"`
	InstanceType   string             `json:"instance_type"`
	Hostname       string             `json:"hostname,omitempty"`
	ShellPrompt    string             `json:"shell_prompt,omitempty"`
	OsType           string             `json:"os_type,omitempty"`
	RequiredFeatures string             `json:"required_features,omitempty"`
	SourceType       string             `json:"source_type"`
	GitRepository  string             `json:"git_repository,omitempty"`
	GitBranch      string             `json:"git_branch"`
	SourcePath     string             `json:"source_path,omitempty"`
	FlagsEnabled     bool               `json:"flags_enabled"`
	// HasFlagSteps tells a learner, whose copy has no steps, that the scenario
	// has flags to find: flags_enabled alone misses editor-built flag steps.
	HasFlagSteps     bool               `json:"has_flag_steps"`
	AllowedFlagPaths string             `json:"allowed_flag_paths,omitempty"`
	CrashTraps     bool               `json:"crash_traps"`
	// No omitempty: the learner view reads this to decide whether to show
	// the exposed-ports panel, and a missing key must not read as "unknown".
	PortExposureAllowed bool          `json:"port_exposure_allowed"`

	// Kind is course or challenge (models.ScenarioKind*).
	Kind string `json:"kind"`

	// TagKeys are the keys of the lab's tags, in order: what an edit sends
	// back. Tags are the same tags drawn in the request's language.
	TagKeys []string    `json:"tag_keys"`
	Tags    []LabTagRef `json:"tags"`

	AllowRewiring bool `json:"allow_rewiring"`
	// NeedsDesktop: the lab runs only where a desktop of it can be shown.
	NeedsDesktop bool `json:"needs_desktop"`
	// MachineCount is how many machines the lab has, its main one included.
	MachineCount int `json:"machine_count"`
	// No omitempty: the learner's page opens the console on the machine it names.
	Machine        string             `json:"machine"`
	// The apps the learner's machine offers; the page shows only those.
	MachineApps    string             `json:"machine_apps,omitempty"`
	// Terminal or desktop; on a terminal the apps are ignored.
	MachineDisplay string             `json:"machine_display,omitempty"`
	// JSON object of the boot keys set over the platform's defaults.
	MachineBoot    string             `json:"machine_boot,omitempty"`
	// No omitempty: the editor shows the switch off, not unknown.
	MachineNetwork bool `json:"machine_network"`

	// Which languages this scenario is offered in, and which one its own
	// fields are written in. Without these on the output an editor cannot
	// know a scenario is translatable at all.
	DefaultLocale  string             `json:"default_locale,omitempty"`
	Locales        string             `json:"locales,omitempty"`
	Objectives     string             `json:"objectives,omitempty"`
	Prerequisites  string             `json:"prerequisites,omitempty"`
	IntroText      string             `json:"intro_text,omitempty"`
	FinishText     string             `json:"finish_text,omitempty"`
	CreatedByID    string             `json:"created_by_id"`
	OrganizationID *uuid.UUID         `json:"organization_id,omitempty"`
	IsPublic       bool               `json:"is_public"`
	// MachineTemplateID is the machine template the lab runs on.
	MachineTemplateID *uuid.UUID `json:"machine_template_id,omitempty"`
	// CanManage is the backend's own CanManageScenario verdict for the caller —
	// the one rule behind PATCH, archive, unarchive and delete — so clients
	// show edit and retire controls exactly where the write would succeed
	// instead of guessing from memberships. The redactor settles it.
	CanManage      bool               `json:"can_manage"`
	// CanRun is the backend's CanRunScenario verdict for the caller: they may
	// read the scenario in full, preview, assign, export and copy it.
	CanRun         bool               `json:"can_run"`
	SetupScript    string             `json:"setup_script,omitempty"`
	ArchivedAt     *time.Time         `json:"archived_at,omitempty"`
	CreatedAt      time.Time          `json:"created_at"`
	UpdatedAt      time.Time          `json:"updated_at"`
	Steps                  []ScenarioStepOutput          `json:"steps,omitempty"`
	CompatibleInstanceTypes []ScenarioInstanceTypeOutput `json:"compatible_instance_types,omitempty"`
}

// ScenarioInstanceType DTOs
type CreateScenarioInstanceTypeInput struct {
	ScenarioID   uuid.UUID `json:"scenario_id" mapstructure:"scenario_id" binding:"required"`
	InstanceType string    `json:"instance_type" mapstructure:"instance_type" binding:"required"`
	OsType       string    `json:"os_type,omitempty" mapstructure:"os_type"`
	Priority     int       `json:"priority,omitempty" mapstructure:"priority"`
}

type EditScenarioInstanceTypeInput struct {
	InstanceType *string `json:"instance_type,omitempty" mapstructure:"instance_type"`
	OsType       *string `json:"os_type,omitempty" mapstructure:"os_type"`
	Priority     *int    `json:"priority,omitempty" mapstructure:"priority"`
}

type ScenarioInstanceTypeOutput struct {
	ID           uuid.UUID `json:"id"`
	ScenarioID   uuid.UUID `json:"scenario_id"`
	InstanceType string    `json:"instance_type"`
	OsType       string    `json:"os_type,omitempty"`
	Priority     int       `json:"priority"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}
