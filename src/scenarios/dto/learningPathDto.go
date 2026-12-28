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
	// Classes are the open classes that run the path, within the organizations
	// where the reader teaches (all of them for an administrator): an edit
	// reaches them.
	Classes   []PathClass `json:"classes" ems:"computed"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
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

// PathPlace is where an assignment's lab sits in the class's learning path:
// absent for a lab assigned on its own. Position counts from 1 among the
// path's labs that still resolve, 0 for a lab that no longer does; LabCount
// is how many there are, for "X of N labs done".
type PathPlace struct {
	LearningPathID    uuid.UUID `json:"learning_path_id"`
	LearningPathTitle string    `json:"learning_path_title"`
	Position          int       `json:"path_position"`
	LabCount          int       `json:"path_lab_count"`
}

// PathClass is a class that runs a learning path.
type PathClass struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}
