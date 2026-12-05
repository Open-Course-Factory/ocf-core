package dto

import (
	"time"

	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
)

// MachineTemplateNoWrite stands for the create and edit inputs of machine
// templates, which have no write route yet.
type MachineTemplateNoWrite struct{}

// MachineTemplateOutput - DTO for machine template responses
type MachineTemplateOutput struct {
	ID                      uuid.UUID                    `json:"id"`
	Name                    string                       `json:"name"`
	Title                   string                       `json:"title"`
	Description             string                       `json:"description,omitempty"`
	OrganizationID          *uuid.UUID                   `json:"organization_id,omitempty"`
	CreatedByID             string                       `json:"created_by_id"`
	IsPublic                bool                         `json:"is_public"`
	Kind                    string                       `json:"kind"`
	Ports                   []models.MachinePort         `json:"ports"`
	InstanceKind            string                       `json:"instance_kind"`
	BrowserReady            bool                         `json:"browser_ready"`
	Disks                   []models.MachineDisk         `json:"disks"`
	FrozenAt                *time.Time                   `json:"frozen_at,omitempty"`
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
