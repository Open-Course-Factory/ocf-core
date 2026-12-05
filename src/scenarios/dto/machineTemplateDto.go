package dto

import (
	"time"

	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
)

// CreateMachineTemplateInput is a new machine template. Binding tags are
// inert on entity routes: the template hooks validate it.
type CreateMachineTemplateInput struct {
	Name             string               `json:"name" mapstructure:"name"`
	Title            string               `json:"title" mapstructure:"title"`
	Description      string               `json:"description" mapstructure:"description"`
	OrganizationID   *uuid.UUID           `json:"organization_id" mapstructure:"organization_id"`
	IsPublic         bool                 `json:"is_public" mapstructure:"is_public"`
	Kind             string               `json:"kind" mapstructure:"kind"`
	Ports            []models.MachinePort `json:"ports" mapstructure:"ports"`
	InstanceKind     string               `json:"instance_kind" mapstructure:"instance_kind"`
	BrowserReady     bool                 `json:"browser_ready" mapstructure:"browser_ready"`
	Prebuild         bool                 `json:"prebuild" mapstructure:"prebuild"`
	Disks            []models.MachineDisk `json:"disks" mapstructure:"disks"`
	InstanceType     string               `json:"instance_type" mapstructure:"instance_type"`
	OsType           string               `json:"os_type" mapstructure:"os_type"`
	Hostname         string               `json:"hostname" mapstructure:"hostname"`
	ShellPrompt      string               `json:"shell_prompt" mapstructure:"shell_prompt"`
	SessionUser      *int                 `json:"session_user" mapstructure:"session_user"`
	RequiredFeatures string               `json:"required_features" mapstructure:"required_features"`
	BuildFeatures    string               `json:"build_features" mapstructure:"build_features"`
	SetupScript      string               `json:"setup_script" mapstructure:"setup_script"`
	MachineApps      string               `json:"machine_apps" mapstructure:"machine_apps"`
	MachineDisplay   string               `json:"machine_display" mapstructure:"machine_display"`
	MachineBoot      string               `json:"machine_boot" mapstructure:"machine_boot"`
	// CompatibleInstanceTypes are the distributions the machine boots, first
	// choice first, as on a lab.
	CompatibleInstanceTypes []MachineImageInput `json:"compatible_instance_types" mapstructure:"compatible_instance_types"`
}

// MachineImageInput is one distribution a template boots.
type MachineImageInput struct {
	InstanceType string `json:"instance_type" mapstructure:"instance_type"`
	OsType       string `json:"os_type" mapstructure:"os_type"`
	Priority     int    `json:"priority" mapstructure:"priority"`
}

// EditMachineTemplateInput changes a machine template. The organization and
// the author are not editable. Mode says what happens to the labs running on
// the template (MachineTemplateEditMode*); a template no lab uses needs none.
type EditMachineTemplateInput struct {
	Name             *string               `json:"name" mapstructure:"name"`
	Title            *string               `json:"title" mapstructure:"title"`
	Description      *string               `json:"description" mapstructure:"description"`
	IsPublic         *bool                 `json:"is_public" mapstructure:"is_public"`
	Kind             *string               `json:"kind" mapstructure:"kind"`
	Ports            *[]models.MachinePort `json:"ports" mapstructure:"ports"`
	InstanceKind     *string               `json:"instance_kind" mapstructure:"instance_kind"`
	BrowserReady     *bool                 `json:"browser_ready" mapstructure:"browser_ready"`
	Prebuild         *bool                 `json:"prebuild" mapstructure:"prebuild"`
	Disks            *[]models.MachineDisk `json:"disks" mapstructure:"disks"`
	InstanceType     *string               `json:"instance_type" mapstructure:"instance_type"`
	OsType           *string               `json:"os_type" mapstructure:"os_type"`
	Hostname         *string               `json:"hostname" mapstructure:"hostname"`
	ShellPrompt      *string               `json:"shell_prompt" mapstructure:"shell_prompt"`
	SessionUser      *int                  `json:"session_user" mapstructure:"session_user"`
	RequiredFeatures *string               `json:"required_features" mapstructure:"required_features"`
	BuildFeatures    *string               `json:"build_features" mapstructure:"build_features"`
	SetupScript      *string               `json:"setup_script" mapstructure:"setup_script"`
	MachineApps      *string               `json:"machine_apps" mapstructure:"machine_apps"`
	MachineDisplay   *string               `json:"machine_display" mapstructure:"machine_display"`
	MachineBoot      *string               `json:"machine_boot" mapstructure:"machine_boot"`
	// CompatibleInstanceTypes, when sent, replaces the template's images.
	CompatibleInstanceTypes *[]MachineImageInput `json:"compatible_instance_types" mapstructure:"compatible_instance_types"`
	Mode                    *string              `json:"mode" mapstructure:"mode"`
}

// MachineTemplateOutput - DTO for machine template responses
type MachineTemplateOutput struct {
	ID             uuid.UUID            `json:"id"`
	Name           string               `json:"name"`
	Title          string               `json:"title"`
	Description    string               `json:"description,omitempty"`
	OrganizationID *uuid.UUID           `json:"organization_id,omitempty"`
	CreatedByID    string               `json:"created_by_id"`
	IsPublic       bool                 `json:"is_public"`
	Kind           string               `json:"kind"`
	Ports          []models.MachinePort `json:"ports"`
	InstanceKind   string               `json:"instance_kind"`
	BrowserReady   bool                 `json:"browser_ready"`
	Prebuild       bool                 `json:"prebuild"`
	Disks          []models.MachineDisk `json:"disks"`
	FrozenAt       *time.Time           `json:"frozen_at,omitempty"`
	LabOwned       bool                 `json:"lab_owned"`
	// CanManage is scenarioHooks.CanManageMachineTemplate for the caller:
	// whether an edit or a delete would pass (a public template is
	// administrators' only). A frozen template still refuses edits.
	CanManage bool `json:"can_manage"`
	// Builds are the backends' builds of the template's recipe, when it asks
	// for them (Prebuild).
	Builds []TemplateBuildOutput `json:"builds"`
	// RecipeHash is what the builds are found by; never sent.
	RecipeHash              string                       `json:"-"`
	InstanceType            string                       `json:"instance_type"`
	OsType                  string                       `json:"os_type,omitempty"`
	Hostname                string                       `json:"hostname,omitempty"`
	ShellPrompt             string                       `json:"shell_prompt,omitempty"`
	SessionUser             *int                         `json:"session_user,omitempty"`
	RequiredFeatures        string                       `json:"required_features,omitempty"`
	BuildFeatures           string                       `json:"build_features,omitempty"`
	SetupScript             string                       `json:"setup_script,omitempty"`
	MachineApps             string                       `json:"machine_apps,omitempty"`
	MachineDisplay          string                       `json:"machine_display,omitempty"`
	MachineBoot             string                       `json:"machine_boot,omitempty"`
	CompatibleInstanceTypes []ScenarioInstanceTypeOutput `json:"compatible_instance_types,omitempty"`
	CreatedAt               time.Time                    `json:"created_at"`
	UpdatedAt               time.Time                    `json:"updated_at"`
}

// CreateOrgMachineTemplateInput is a new template of the organization the
// path names. CopyOf, when set and the input names no images, is a template
// whose images the new one takes.
type CreateOrgMachineTemplateInput struct {
	CreateMachineTemplateInput
	CopyOf *uuid.UUID `json:"copy_of"`
}

// MachineTemplateTestBootOutput is the terminal a test boot started; the
// front opens it by its session id. No setup script runs on a test boot, so
// there is no setup output to report.
type MachineTemplateTestBootOutput struct {
	TerminalSessionID string    `json:"terminal_session_id"`
	ExpiresAt         time.Time `json:"expires_at"`
	Backend           string    `json:"backend,omitempty"`
}

// TemplateBuildOutput is one backend's build of a template: building, ready,
// error, or unsupported (a terminal server that does not build templates).
type TemplateBuildOutput struct {
	Backend string `json:"backend"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	// Output is the end of what the setup script printed, only from GET
	// /machine-templates/:id/builds, for those who may manage the template.
	Output string `json:"output,omitempty"`
}

// MachineTemplateBuildsOutput answers GET /machine-templates/:id/builds.
type MachineTemplateBuildsOutput struct {
	Builds []TemplateBuildOutput `json:"builds"`
}
