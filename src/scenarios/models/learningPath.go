package models

import (
	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// MaxLabsOnPath caps a learning path: a longer one is a catalogue, not a path.
const MaxLabsOnPath = 50

// MaxLearningPathTitleLength is the title column's size, in characters.
const MaxLearningPathTitleLength = 200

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

// LabsOnPath is the one answer to "which labs of this path does a reader get":
// its labs in order, less those that no longer resolve (ResolvingLabs). The
// stored list keeps them, so a lab brought back returns.
func LabsOnPath(db *gorm.DB, path *LearningPath) ([]uuid.UUID, error) {
	resolving, err := ResolvingLabs(db, path.ScenarioIDs, path.IsPublic)
	if err != nil {
		return nil, err
	}
	return KeepResolvingInOrder(path.ScenarioIDs, resolving), nil
}

// ResolvingLabs are those of ids a path still resolves, in one query for any
// number of paths of the same publicity: a lab deleted or archived drops out,
// and on a public path so does a lab no longer in the public catalogue.
func ResolvingLabs(db *gorm.DB, ids []uuid.UUID, public bool) (map[uuid.UUID]bool, error) {
	resolving := map[uuid.UUID]bool{}
	if len(ids) == 0 {
		return resolving, nil
	}
	labs := NotArchived(db.Model(&Scenario{}))
	if public {
		labs = PublicCatalogue(db.Model(&Scenario{}))
	}
	var found []uuid.UUID
	if err := labs.Where("scenarios.id IN ?", ids).Pluck("scenarios.id", &found).Error; err != nil {
		return nil, err
	}
	for _, id := range found {
		resolving[id] = true
	}
	return resolving, nil
}

// KeepResolvingInOrder is ordered less the labs resolving does not hold.
func KeepResolvingInOrder(ordered []uuid.UUID, resolving map[uuid.UUID]bool) []uuid.UUID {
	labs := make([]uuid.UUID, 0, len(ordered))
	for _, id := range ordered {
		if resolving[id] {
			labs = append(labs, id)
		}
	}
	return labs
}

// LearningPathFollow records that a user follows a path: what puts a locked
// path's order on their launches. Progress is never stored: it is read from
// their runs. One live follow per user and path; an unfollowed one may be
// followed again.
type LearningPathFollow struct {
	entityManagementModels.BaseModel
	UserID         string    `gorm:"type:varchar(255);not null;index:idx_learning_path_follow,unique,where:deleted_at IS NULL" json:"user_id" mapstructure:"user_id"`
	LearningPathID uuid.UUID `gorm:"type:uuid;not null;index;index:idx_learning_path_follow,unique,where:deleted_at IS NULL" json:"learning_path_id" mapstructure:"learning_path_id"`
}

func (f LearningPathFollow) GetBaseModel() entityManagementModels.BaseModel { return f.BaseModel }

func (LearningPathFollow) GetReferenceObject() string { return "LearningPathFollow" }

func (LearningPathFollow) TableName() string { return "learning_path_follows" }
