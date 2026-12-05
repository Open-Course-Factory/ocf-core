package dto

import (
	"time"

	"github.com/google/uuid"
)

// CreateMachineTemplateInput - DTO for creating a machine template
type CreateMachineTemplateInput struct {
	Name             string     `json:"name" mapstructure:"name" binding:"required"`
	Title            string     `json:"title" mapstructure:"title"`
	Description      string     `json:"description,omitempty" mapstructure:"description"`
	OrganizationID   *uuid.UUID `json:"organization_id,omitempty" mapstructure:"organization_id"`
	IsPublic         bool       `json:"is_public,omitempty" mapstructure:"is_public"`
	InstanceType     string     `json:"instance_type" mapstructure:"instance_type" binding:"required"`
	OsType           string     `json:"os_type,omitempty" mapstructure:"os_type"`
	Hostname         string     `json:"hostname,omitempty" mapstructure:"hostname"`
	ShellPrompt      string     `json:"shell_prompt,omitempty" mapstructure:"shell_prompt"`
	SessionUser      *int       `json:"session_user,omitempty" mapstructure:"session_user"`
	RequiredFeatures string     `json:"required_features,omitempty" mapstructure:"required_features"`
	BuildFeatures    string     `json:"build_features,omitempty" mapstructure:"build_features"`
	SetupScript      string     `json:"setup_script,omitempty" mapstructure:"setup_script"`
	MachineApps      string     `json:"machine_apps,omitempty" mapstructure:"machine_apps"`
	MachineDisplay   string     `json:"machine_display,omitempty" mapstructure:"machine_display"`
	MachineBoot      string     `json:"machine_boot,omitempty" mapstructure:"machine_boot"`
}

// EditMachineTemplateInput - DTO for editing a machine template (partial updates)
type EditMachineTemplateInput struct {
	Name             *string    `json:"name,omitempty" mapstructure:"name"`
	Title            *string    `json:"title,omitempty" mapstructure:"title"`
	Description      *string    `json:"description,omitempty" mapstructure:"description"`
	OrganizationID   *uuid.UUID `json:"organization_id,omitempty" mapstructure:"organization_id"`
	IsPublic         *bool      `json:"is_public,omitempty" mapstructure:"is_public"`
	InstanceType     *string    `json:"instance_type,omitempty" mapstructure:"instance_type"`
	OsType           *string    `json:"os_type,omitempty" mapstructure:"os_type"`
	Hostname         *string    `json:"hostname,omitempty" mapstructure:"hostname"`
	ShellPrompt      *string    `json:"shell_prompt,omitempty" mapstructure:"shell_prompt"`
	SessionUser      *int       `json:"session_user,omitempty" mapstructure:"session_user"`
	RequiredFeatures *string    `json:"required_features,omitempty" mapstructure:"required_features"`
	BuildFeatures    *string    `json:"build_features,omitempty" mapstructure:"build_features"`
	SetupScript      *string    `json:"setup_script,omitempty" mapstructure:"setup_script"`
	MachineApps      *string    `json:"machine_apps,omitempty" mapstructure:"machine_apps"`
	MachineDisplay   *string    `json:"machine_display,omitempty" mapstructure:"machine_display"`
	MachineBoot      *string    `json:"machine_boot,omitempty" mapstructure:"machine_boot"`
}

// MachineTemplateOutput - DTO for machine template responses
type MachineTemplateOutput struct {
	ID                      uuid.UUID                    `json:"id"`
	Name                    string                       `json:"name"`
	Title                   string                       `json:"title"`
	Description             string                       `json:"description,omitempty"`
	CreatedByID             string                       `json:"created_by_id"`
	OrganizationID          *uuid.UUID                   `json:"organization_id,omitempty"`
	IsPublic                bool                         `json:"is_public"`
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
