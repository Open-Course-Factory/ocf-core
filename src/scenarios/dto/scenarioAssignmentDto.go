package dto

import (
	"time"

	"github.com/google/uuid"
)

// CreateScenarioAssignmentInput - DTO for creating a new scenario assignment
type CreateScenarioAssignmentInput struct {
	ScenarioID     uuid.UUID  `json:"scenario_id" mapstructure:"scenario_id" binding:"required"`
	GroupID        *uuid.UUID `json:"group_id,omitempty" mapstructure:"group_id"`
	OrganizationID *uuid.UUID `json:"organization_id,omitempty" mapstructure:"organization_id"`
	Scope          string     `json:"scope" mapstructure:"scope" binding:"required,oneof=group org"`
	StartDate      *time.Time `json:"start_date,omitempty" mapstructure:"start_date"`
	Deadline       *time.Time `json:"deadline,omitempty" mapstructure:"deadline"`
	IsActive       bool       `json:"is_active,omitempty" mapstructure:"is_active"`
	Backend        string     `json:"backend,omitempty" mapstructure:"backend"`
	CourseName     string     `json:"course_name,omitempty" mapstructure:"course_name"`
}

// EditScenarioAssignmentInput - DTO for editing a scenario assignment (partial updates)
type EditScenarioAssignmentInput struct {
	StartDate *time.Time `json:"start_date,omitempty" mapstructure:"start_date"`
	Deadline  *time.Time `json:"deadline,omitempty" mapstructure:"deadline"`
	IsActive  *bool      `json:"is_active,omitempty" mapstructure:"is_active"`
	// Backend set to "" returns the assignment to automatic placement.
	Backend *string `json:"backend,omitempty" mapstructure:"backend"`
	// CourseName set to "" takes the lab out of its course.
	CourseName *string `json:"course_name,omitempty" mapstructure:"course_name"`
}

// ScenarioAssignmentOutput - DTO for scenario assignment responses
type ScenarioAssignmentOutput struct {
	ID             uuid.UUID  `json:"id"`
	ScenarioID     uuid.UUID  `json:"scenario_id"`
	GroupID        *uuid.UUID `json:"group_id,omitempty"`
	OrganizationID *uuid.UUID `json:"organization_id,omitempty"`
	Scope          string     `json:"scope"`
	CreatedByID    string     `json:"created_by_id"`
	StartDate      *time.Time `json:"start_date,omitempty"`
	Deadline       *time.Time `json:"deadline,omitempty"`
	IsActive       bool       `json:"is_active"`
	Backend        string     `json:"backend"`
	CourseName     string     `json:"course_name"`
	// ResultsPublishedAt is read-only here: only the teacher publish route
	// writes it.
	ResultsPublishedAt *time.Time `json:"results_published_at"`
	// StepGate is read-only here too: only the teacher step-gate route writes it.
	StepGate *int `json:"step_gate"`
	// LearningPathID is read-only too: only the class path routes write it.
	LearningPathID *uuid.UUID `json:"learning_path_id,omitempty"`
	// RemovedFromPath: the path no longer holds this lab (switched off).
	RemovedFromPath bool `json:"removed_from_path"`
	// PathPlace is the lab's path title, its position and the path's lab
	// count (services.PathPlaces), filled on reads; absent for a lab on its
	// own.
	*PathPlace
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Scenario  *ScenarioOutput `json:"scenario,omitempty"`
}
