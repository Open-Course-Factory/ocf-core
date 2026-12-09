package dto

import (
	"time"

	"github.com/google/uuid"
)

// CreateLabPreparationInput is one learner's preparation, written by the
// server only: the generic LabPreparation routes are read-only, for
// administrators; a class's managers use /teacher/groups/:groupId/scenarios/:scenarioId/prepare.
type CreateLabPreparationInput struct {
	GroupID           uuid.UUID  `json:"group_id"`
	ScenarioID        uuid.UUID  `json:"scenario_id"`
	UserID            string     `json:"user_id"`
	RequestedBy       string     `json:"requested_by"`
	OrganizationID    *uuid.UUID `json:"organization_id,omitempty"`
	Backend           string     `json:"backend"`
	Status            string     `json:"status"`
	Reason            string     `json:"reason,omitempty"`
	Message           string     `json:"message,omitempty"`
	ScenarioSessionID *uuid.UUID `json:"scenario_session_id,omitempty"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
}

// EditLabPreparationInput is empty: only the queue moves a preparation.
type EditLabPreparationInput struct{}

type LabPreparationOutput struct {
	ID uuid.UUID `json:"id"`
	CreateLabPreparationInput
	CreatedAt time.Time `json:"created_at"`
}
