package dto

import (
	"time"

	"soli/formations/src/auth/access"
	"soli/formations/src/scenarios/models"
	terminalDto "soli/formations/src/terminalTrainer/dto"

	"github.com/google/uuid"
)

// CreateMachineTemplateInput is a new machine template. Binding tags are
// inert on entity routes: the template hooks validate it.
type CreateMachineTemplateInput struct {
	Name             string               `json:"name" mapstructure:"name"`
	Title            string               `json:"title" mapstructure:"title"`
	Description      string               `json:"description" mapstructure:"description"`
	CategoryID       *uuid.UUID           `json:"category_id" mapstructure:"category_id"`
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
	MachineLayers    string               `json:"machine_layers" mapstructure:"machine_layers"`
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
// EditMachineTemplateInput: a category_id of "" or null takes the category off.
type EditMachineTemplateInput struct {
	Name             *string               `json:"name" mapstructure:"name"`
	Title            *string               `json:"title" mapstructure:"title"`
	Description      *string               `json:"description" mapstructure:"description"`
	CategoryID       *string               `json:"category_id" mapstructure:"category_id"`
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
	MachineLayers    *string               `json:"machine_layers" mapstructure:"machine_layers"`
	MachineDisplay   *string               `json:"machine_display" mapstructure:"machine_display"`
	MachineBoot      *string               `json:"machine_boot" mapstructure:"machine_boot"`
	// CompatibleInstanceTypes, when sent, replaces the template's images.
	CompatibleInstanceTypes *[]MachineImageInput `json:"compatible_instance_types" mapstructure:"compatible_instance_types"`
	Mode                    *string              `json:"mode" mapstructure:"mode"`
}

// MachineTemplateOutput - DTO for machine template responses
type MachineTemplateOutput struct {
	// Permissions are the declared update and delete rules; can_manage and
	// can_apply_to_all stay for the front, which still reads them.
	access.WithPermissions
	ID             uuid.UUID                   `json:"id"`
	Name           string                      `json:"name"`
	Title          string                      `json:"title"`
	Description    string                      `json:"description,omitempty"`
	Category       *MachineTemplateCategoryRef `json:"category"`
	OrganizationID *uuid.UUID                  `json:"organization_id,omitempty"`
	CreatedByID    string                      `json:"created_by_id"`
	IsPublic       bool                        `json:"is_public"`
	Kind           string                      `json:"kind"`
	Ports          []models.MachinePort        `json:"ports"`
	InstanceKind   string                      `json:"instance_kind"`
	BrowserReady   bool                        `json:"browser_ready"`
	Prebuild       bool                        `json:"prebuild"`
	Disks          []models.MachineDisk        `json:"disks"`
	FrozenAt       *time.Time                  `json:"frozen_at,omitempty"`
	LabOwned       bool                        `json:"lab_owned"`
	// CanManage is scenarioHooks.CanManageMachineTemplate for the caller:
	// whether an edit or a delete would pass (a public template is
	// administrators' only). A frozen template still refuses edits.
	CanManage bool `json:"can_manage"`
	// CanApplyToAll is scenarioHooks.CanApplyEditToAllLabs for the caller:
	// whether an edit in mode "all" would pass. A front greys that choice
	// when false.
	CanApplyToAll bool `json:"can_apply_to_all"`
	// UsedByLabs is how many live labs run on the template (the usage route's
	// count, archived labs included); 0 is an unused template.
	UsedByLabs int `json:"used_by_labs"`
	// LastUsedAt is when the latest run of a lab on it started, deleted labs'
	// runs included; null when none ran.
	LastUsedAt *time.Time `json:"last_used_at"`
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
	MachineLayers           string                       `json:"machine_layers,omitempty"`
	MachineDisplay          string                       `json:"machine_display,omitempty"`
	MachineBoot             string                       `json:"machine_boot,omitempty"`
	CompatibleInstanceTypes []ScenarioInstanceTypeOutput `json:"compatible_instance_types"`
	CreatedAt               time.Time                    `json:"created_at"`
	UpdatedAt               time.Time                    `json:"updated_at"`

	// BrowserRefusal is why the learner's browser cannot run the template's
	// machine, one of browser_limits, browser_image, browser_vm_or_disks
	// (models.MachineTemplate.BrowserRefusal); "" when it can.
	BrowserRefusal string `json:"browser_refusal"`

	// Distribution is the catalogue distribution a launch of the template
	// would get now (services.TemplateDistribution); absent when the
	// catalogue cannot tell. A lab's own template names only a size and an
	// os type: this is where its distribution shows.
	Distribution string `json:"distribution,omitempty"`
}

// CreateOrgMachineTemplateInput is a new template of the organization the
// path names. CopyOf, when set and the input names no images, is a template
// whose images the new one takes.
type CreateOrgMachineTemplateInput struct {
	CreateMachineTemplateInput
	CopyOf *uuid.UUID `json:"copy_of"`
}

// MachineTemplateTestBootOutput is the terminal a test boot started; the
// front opens it by its session id, and reads the boot (BootID) for how its
// setup script goes.
type MachineTemplateTestBootOutput struct {
	TerminalSessionID string    `json:"terminal_session_id"`
	ExpiresAt         time.Time `json:"expires_at"`
	Backend           string    `json:"backend,omitempty"`
	BootID            uuid.UUID `json:"boot_id"`
}

// MachineTemplateSessionOutput is the session a template session started,
// as start-composed-session answers it, and the boot (BootID) that says how
// the machine's setup goes: the machine is up even when its setup fails.
type MachineTemplateSessionOutput struct {
	terminalDto.TerminalSessionResponse
	BootID uuid.UUID `json:"boot_id"`
}

// MachineTemplateBootOutput is how a template machine's setup goes:
// running_setup, then ready once the script ran to its exit status (whatever
// that status: setup_exit_code tells), or failed when it was interrupted.
type MachineTemplateBootOutput struct {
	BootID            uuid.UUID `json:"boot_id"`
	Status            string    `json:"status"`
	ElapsedSeconds    int       `json:"elapsed_seconds"`
	TerminalSessionID string    `json:"terminal_session_id"`
	MachineSetupReport
}

// MachineTemplateStartOption is what a start of the template would be: the
// size it resolves and whether it would be allowed, with the reason it would
// be refused.
type MachineTemplateStartOption struct {
	TemplateID uuid.UUID                     `json:"template_id"`
	SizeKey    string                        `json:"size_key"`
	Size       MachineTemplateStartSize      `json:"size"`
	Allowed    bool                          `json:"allowed"`
	Reason     string                        `json:"reason,omitempty"`
	Features   []MachineTemplateStartFeature `json:"features"`
}

type MachineTemplateStartSize struct {
	Name    string `json:"name"`
	CPUMcpu int    `json:"cpu_mcpu"`
	Memory  string `json:"memory"`
}

type MachineTemplateStartFeature struct {
	Key     string `json:"key"`
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

// MachineSetupReport is how a template machine's setup script went.
type MachineSetupReport struct {
	// SetupOutput is what the setup script printed, stdout then stderr.
	SetupOutput string `json:"setup_output"`
	// SetupExitCode is the setup script's exit status: null when the
	// template has no setup script or the machine was copied from its build,
	// -1 when it could not be run.
	SetupExitCode *int `json:"setup_exit_code"`
	// SetupFromBuild says the machine was copied from the template's ready
	// build, its setup script already run: SetupOutput is then what the
	// script printed when the build ran it.
	SetupFromBuild bool `json:"setup_from_build"`
}

// TemplateBuildOutput is one backend's build of a template: building, ready,
// error, or unsupported (a terminal server that does not build templates).
// MachineTemplateCategoryRef names a template's category.
type MachineTemplateCategoryRef struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	NameEn *string   `json:"name_en,omitempty"`
}

type CreateMachineTemplateCategoryInput struct {
	Name          string  `json:"name" mapstructure:"name"`
	Description   string  `json:"description" mapstructure:"description"`
	NameEn        *string `json:"name_en" mapstructure:"name_en"`
	DescriptionEn *string `json:"description_en" mapstructure:"description_en"`
	DisplayOrder  int     `json:"display_order" mapstructure:"display_order"`
}

type EditMachineTemplateCategoryInput struct {
	Name          *string `json:"name" mapstructure:"name"`
	Description   *string `json:"description" mapstructure:"description"`
	NameEn        *string `json:"name_en" mapstructure:"name_en"`
	DescriptionEn *string `json:"description_en" mapstructure:"description_en"`
	DisplayOrder  *int    `json:"display_order" mapstructure:"display_order"`
}

type MachineTemplateCategoryOutput struct {
	ID            uuid.UUID `json:"id"`
	Name          string    `json:"name"`
	Description   string    `json:"description,omitempty"`
	NameEn        *string   `json:"name_en,omitempty"`
	DescriptionEn *string   `json:"description_en,omitempty"`
	DisplayOrder  int       `json:"display_order"`
}

// StartMachineTemplateSessionInput names the terminal (the template's title
// when empty) and the organization it is started in.
type StartMachineTemplateSessionInput struct {
	Name           string `json:"name"`
	OrganizationID string `json:"organization_id"`
}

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
