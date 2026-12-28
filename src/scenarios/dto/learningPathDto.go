package dto

import (
	"time"

	"soli/formations/src/auth/access"

	"github.com/google/uuid"
)

type CreateLearningPathInput struct {
	Title          string      `json:"title" mapstructure:"title"`
	Description    string      `json:"description" mapstructure:"description"`
	OrganizationID *uuid.UUID  `json:"organization_id,omitempty" mapstructure:"organization_id"`
	IsPublic       bool        `json:"is_public" mapstructure:"is_public"`
	SharedInOrg    bool        `json:"shared_in_org" mapstructure:"shared_in_org"`
	LockedOrder    bool        `json:"locked_order" mapstructure:"locked_order"`
	ScenarioIDs    []uuid.UUID `json:"scenario_ids" mapstructure:"scenario_ids"`
}

// EditLearningPathInput changes a path; its organization never changes.
type EditLearningPathInput struct {
	Title       *string      `json:"title" mapstructure:"title"`
	Description *string      `json:"description" mapstructure:"description"`
	IsPublic    *bool        `json:"is_public" mapstructure:"is_public"`
	SharedInOrg *bool        `json:"shared_in_org" mapstructure:"shared_in_org"`
	LockedOrder *bool        `json:"locked_order" mapstructure:"locked_order"`
	ScenarioIDs *[]uuid.UUID `json:"scenario_ids" mapstructure:"scenario_ids"`
}

// LearningPathOutput is a path as its reader may follow it: ScenarioIDs holds
// only the labs that still resolve for it (models.LabsOnPath). Permissions
// are the declared update and delete rules, which the front gates its edit
// and delete actions on.
type LearningPathOutput struct {
	access.WithPermissions
	ID             uuid.UUID   `json:"id"`
	Title          string      `json:"title"`
	Description    string      `json:"description"`
	OrganizationID *uuid.UUID  `json:"organization_id,omitempty"`
	CreatedByID    string      `json:"created_by_id"`
	IsPublic       bool        `json:"is_public"`
	SharedInOrg    bool        `json:"shared_in_org"`
	LockedOrder    bool        `json:"locked_order"`
	ScenarioIDs    []uuid.UUID `json:"scenario_ids"`
	// ClassesCount is how many classes run the path: its edit reaches them all.
	ClassesCount int       `json:"classes_count" ems:"computed"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type CreateLearningPathFollowInput struct {
	LearningPathID uuid.UUID `json:"learning_path_id" mapstructure:"learning_path_id"`
}

type LearningPathFollowOutput struct {
	ID             uuid.UUID `json:"id"`
	UserID         string    `json:"user_id"`
	LearningPathID uuid.UUID `json:"learning_path_id"`
	CreatedAt      time.Time `json:"created_at"`
}

// LearningPathLabOutput is a lab the trainer's picker offers for a path.
type LearningPathLabOutput struct {
	ID       uuid.UUID `json:"id"`
	Title    string    `json:"title"`
	IsPublic bool      `json:"is_public"`
}
