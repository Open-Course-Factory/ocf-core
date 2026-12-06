package models

import (
	"time"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
)

// A lab preparation's status: waiting for a slot on its server, preparing
// (launched, its run building), then one of the final ones.
const (
	LabPreparationWaiting   = "waiting"
	LabPreparationPreparing = "preparing"
	LabPreparationReady     = "ready"
	LabPreparationRefused   = "refused"
	LabPreparationFailed    = "failed"
	LabPreparationCancelled = "cancelled"
)

// OpenLabPreparationStatuses are the statuses a preparation still moves on
// from: the queue's work.
var OpenLabPreparationStatuses = []string{LabPreparationWaiting, LabPreparationPreparing}

// LabPreparation is one learner's run of a lab that a trainer asked to start
// for their class ahead of the slot. It is the queue: a row waits until fewer
// than the server's limit are preparing, is launched as the learner's own
// launch would be, and holds its slot until the run's build settles.
type LabPreparation struct {
	entityManagementModels.BaseModel
	GroupID    uuid.UUID `gorm:"type:uuid;not null;index:idx_lab_preparations_class" json:"group_id"`
	ScenarioID uuid.UUID `gorm:"type:uuid;not null;index:idx_lab_preparations_class" json:"scenario_id"`
	UserID     string    `gorm:"type:varchar(255);not null" json:"user_id"`
	// RequestedBy is the trainer who asked, recorded on the run as its trainer.
	RequestedBy string `gorm:"type:varchar(255);not null" json:"requested_by"`
	// OrganizationID is the organization the run is launched in; its plan for
	// the learner pays.
	OrganizationID *uuid.UUID `gorm:"type:uuid" json:"organization_id,omitempty"`
	// Backend is the server the class's assignment names, "" for automatic
	// placement: the queue bounds the runs preparing at once per value.
	Backend           string     `gorm:"type:varchar(255);not null;default:''" json:"backend"`
	Status            string     `gorm:"type:varchar(20);not null;index" json:"status"`
	Reason            string     `gorm:"type:varchar(100)" json:"reason,omitempty"`
	Message           string     `gorm:"type:text" json:"message,omitempty"`
	ScenarioSessionID *uuid.UUID `gorm:"type:uuid" json:"scenario_session_id,omitempty"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
}
