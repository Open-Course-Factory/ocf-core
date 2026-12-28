package models

import (
	"log"
	"time"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScenarioAssignment represents an assignment of a scenario to a group or organization
type ScenarioAssignment struct {
	entityManagementModels.BaseModel
	ScenarioID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"scenario_id" mapstructure:"scenario_id"`
	GroupID        *uuid.UUID `gorm:"type:uuid;index" json:"group_id,omitempty" mapstructure:"group_id"`
	OrganizationID *uuid.UUID `gorm:"type:uuid;index" json:"organization_id,omitempty" mapstructure:"organization_id"`
	Scope          string     `gorm:"type:varchar(50);not null" json:"scope" mapstructure:"scope"` // "group" or "org"
	CreatedByID    string     `gorm:"type:varchar(255);not null" json:"created_by_id" mapstructure:"created_by_id"`
	StartDate      *time.Time `json:"start_date,omitempty" mapstructure:"start_date"`
	Deadline       *time.Time `json:"deadline,omitempty" mapstructure:"deadline"`
	IsActive       bool       `gorm:"default:true" json:"is_active" mapstructure:"is_active"`
	// Backend is the host the teacher chose for this assignment's runs; ""
	// lets the system place each run on the least loaded allowed host.
	Backend string `gorm:"type:varchar(255);default:''" json:"backend" mapstructure:"backend"`
	// CourseName is the course the trainer files this lab under in the class; ""
	// files it under none. The labs of a class sharing a name make the course.
	CourseName string `gorm:"type:varchar(100);not null;default:''" json:"course_name" mapstructure:"course_name"`
	// ResultsPublishedAt is when the teacher released exam grades to this
	// class; nil keeps them withheld (services.WithheldGradeSessions). Set
	// only by the teacher publish route: the entity DTOs deliberately do not
	// carry it, so no entity create or PATCH can reach it.
	ResultsPublishedAt *time.Time `json:"results_published_at,omitempty"`
	// StepGate is the order of the first step this class may not enter yet;
	// nil leaves the scenario open (services.stepGateOf). Set only by the
	// teacher step-gate route, for the same reason as ResultsPublishedAt.
	StepGate *int `json:"step_gate,omitempty"`
	// LearningPathID is the path that brought this lab to the class; nil for a
	// lab assigned on its own. Set only by the class path routes and the path's
	// edits (services.SyncClassesWithPath), never by the entity DTOs.
	LearningPathID *uuid.UUID `gorm:"type:uuid;index" json:"learning_path_id,omitempty"`
	// RemovedFromPath marks the assignment of a lab its path no longer holds:
	// switched off, never deleted, it keeps LearningPathID so the class's
	// results still show it under its former path. Put back on the path, it
	// comes back.
	RemovedFromPath bool `gorm:"not null;default:false" json:"removed_from_path"`

	// Relations
	Scenario Scenario `gorm:"foreignKey:ScenarioID" json:"scenario,omitempty"`
}

func (s ScenarioAssignment) GetBaseModel() entityManagementModels.BaseModel {
	return s.BaseModel
}

func (s ScenarioAssignment) GetReferenceObject() string {
	return "ScenarioAssignment"
}

func (ScenarioAssignment) TableName() string {
	return "scenario_assignments"
}

// OpenAssignments is the one definition of an assignment open at now: active,
// started, and not past its deadline. terminalTrainer/models.ScenarioBlockRefusal
// restates it in raw SQL, as that package cannot import this one.
func OpenAssignments(now time.Time) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		return q.Where(`scenario_assignments.is_active = ?
			AND (scenario_assignments.deadline IS NULL OR scenario_assignments.deadline > ?)
			AND (scenario_assignments.start_date IS NULL OR scenario_assignments.start_date <= ?)`, true, now, now)
	}
}

// DropAssignmentsOfDeletedScenarios deletes the assignments whose scenario is
// deleted. Deleting a scenario deletes its assignments since 2026-11-16
// (services.CleanUpDeletedScenario); the ones left by earlier deletions showed
// classes a card with no lab on it. Idempotent: a startup migration.
func DropAssignmentsOfDeletedScenarios(db *gorm.DB) {
	live := db.Model(&Scenario{}).Select("1").Where("scenarios.id = scenario_assignments.scenario_id")
	res := db.Where("NOT EXISTS (?)", live).Delete(&ScenarioAssignment{})
	if res.Error != nil {
		log.Printf("[ASSIGNMENT-MIGRATION] dropping assignments of deleted scenarios: %v", res.Error)
		return
	}
	if res.RowsAffected > 0 {
		log.Printf("[ASSIGNMENT-MIGRATION] dropped %d assignments of deleted scenarios", res.RowsAffected)
	}
}
