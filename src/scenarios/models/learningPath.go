package models

import (
	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// LearningPath is an ordered list of labs a learner follows (#713). A path of
// no organization is the platform's; IsPublic puts it in front of every
// member whose plan follows paths. LockedOrder makes a follower complete each
// lab before launching the next.
type LearningPath struct {
	entityManagementModels.BaseModel
	Title          string     `gorm:"type:varchar(200);not null" json:"title" mapstructure:"title"`
	Description    string     `gorm:"type:text" json:"description" mapstructure:"description"`
	OrganizationID *uuid.UUID `gorm:"type:uuid;index" json:"organization_id,omitempty" mapstructure:"organization_id"`
	CreatedByID    string     `gorm:"type:varchar(255);not null;index" json:"created_by_id" mapstructure:"created_by_id"`
	IsPublic       bool       `gorm:"not null;default:false" json:"is_public" mapstructure:"is_public"`
	// SharedInOrg shows an organization's path to its members; unshared, it
	// is its author's draft.
	SharedInOrg bool `gorm:"not null;default:false" json:"shared_in_org" mapstructure:"shared_in_org"`
	LockedOrder bool `gorm:"not null;default:false" json:"locked_order" mapstructure:"locked_order"`
	// ScenarioIDs are the path's labs, in order. Readers go through LabsOnPath,
	// which drops the ones that no longer resolve.
	ScenarioIDs []uuid.UUID `gorm:"column:scenario_ids;type:text;serializer:json" json:"scenario_ids" mapstructure:"scenario_ids"`
}

func (p LearningPath) GetBaseModel() entityManagementModels.BaseModel { return p.BaseModel }

func (LearningPath) GetReferenceObject() string { return "LearningPath" }

func (LearningPath) TableName() string { return "learning_paths" }

// BeforeSave keeps an organization's path out of the public paths, as
// Scenario.BeforeSave does for labs.
func (p *LearningPath) BeforeSave(tx *gorm.DB) error {
	if p.OrganizationID != nil {
		p.IsPublic = false
		tx.Statement.SetColumn("is_public", false, true)
	}
	return nil
}
