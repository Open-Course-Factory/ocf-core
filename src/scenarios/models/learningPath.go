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

// MaxLearningPathDescriptionLength caps a description, in characters: a path
// introduces its labs, it does not teach them.
const MaxLearningPathDescriptionLength = 2000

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
	resolving, err := ResolvingLabs(db, path.ScenarioIDs, LabSourceOf(path))
	if err != nil {
		return nil, err
	}
	return KeepResolvingInOrder(path.ScenarioIDs, resolving), nil
}

// LabsOnPaths is LabsOnPath for several paths, in one query per lab source:
// the labs of paths[i] are at index i.
func LabsOnPaths(db *gorm.DB, paths []LearningPath) ([][]uuid.UUID, error) {
	idsBySource := map[LabSource][]uuid.UUID{}
	for i := range paths {
		source := LabSourceOf(&paths[i])
		idsBySource[source] = append(idsBySource[source], paths[i].ScenarioIDs...)
	}
	resolvingBySource := map[LabSource]map[uuid.UUID]bool{}
	for source, ids := range idsBySource {
		resolving, err := ResolvingLabs(db, ids, source)
		if err != nil {
			return nil, err
		}
		resolvingBySource[source] = resolving
	}
	labs := make([][]uuid.UUID, len(paths))
	for i := range paths {
		labs[i] = KeepResolvingInOrder(paths[i].ScenarioIDs, resolvingBySource[LabSourceOf(&paths[i])])
	}
	return labs, nil
}

// LabSource is what a path draws its labs from: the public catalogue for a
// public path, an organization's own labs and the public catalogue for an
// organization's path, any live lab for the platform's drafts.
type LabSource struct {
	Public         bool
	OrganizationID uuid.UUID // uuid.Nil: no organization
}

func LabSourceOf(path *LearningPath) LabSource {
	source := LabSource{Public: path.IsPublic}
	if path.OrganizationID != nil {
		source.OrganizationID = *path.OrganizationID
	}
	return source
}

// ResolvingLabs are those of ids that still resolve from source, in one
// query for any number of paths of that source: a lab deleted or archived
// drops out, and so does a lab outside the source.
func ResolvingLabs(db *gorm.DB, ids []uuid.UUID, source LabSource) (map[uuid.UUID]bool, error) {
	resolving := map[uuid.UUID]bool{}
	if len(ids) == 0 {
		return resolving, nil
	}
	var found []uuid.UUID
	if err := LabsFrom(db, source).Where("scenarios.id IN ?", ids).Pluck("scenarios.id", &found).Error; err != nil {
		return nil, err
	}
	for _, id := range found {
		resolving[id] = true
	}
	return resolving, nil
}

// LabsFrom is the query of the live labs a path of source may hold.
func LabsFrom(db *gorm.DB, source LabSource) *gorm.DB {
	if source.Public {
		return PublicCatalogue(db.Model(&Scenario{}))
	}
	live := NotArchived(db.Model(&Scenario{}))
	if source.OrganizationID == uuid.Nil {
		return live
	}
	public := PublicCatalogue(db.Model(&Scenario{})).Select("scenarios.id")
	return live.Where("scenarios.organization_id = ? OR scenarios.id IN (?)", source.OrganizationID, public)
}

// PathAssignmentsInClasses is the base query of a path's class assignments:
// on scenario_assignments joined to live class_groups, the assignments of
// one of pathIDs, those the path removed (RemovedFromPath) included. The sync
// finds a path's classes by any of them, so a path emptied and refilled gives
// its classes their labs back.
func PathAssignmentsInClasses(db *gorm.DB, pathIDs []uuid.UUID) *gorm.DB {
	return db.Model(&ScenarioAssignment{}).
		Joins("JOIN class_groups ON class_groups.id = scenario_assignments.group_id AND class_groups.deleted_at IS NULL").
		Where("scenario_assignments.learning_path_id IN ?", pathIDs)
}

// StillOnPath keeps, on PathAssignmentsInClasses, the assignments the path did
// not remove: what "this class runs this path" means. A lab its trainer
// switched off still belongs to the path there.
func StillOnPath(q *gorm.DB) *gorm.DB {
	return q.Where("scenario_assignments.removed_from_path = ?", false)
}

// ClassesRunningPaths is the one owner of "this class runs this path":
// PathAssignmentsInClasses, StillOnPath.
func ClassesRunningPaths(db *gorm.DB, pathIDs []uuid.UUID) *gorm.DB {
	return PathAssignmentsInClasses(db, pathIDs).Scopes(StillOnPath)
}

// OpenClassesRunningPaths is ClassesRunningPaths for the open classes
// (entityManagementModels.NotArchived): those a path's output lists.
func OpenClassesRunningPaths(db *gorm.DB, pathIDs []uuid.UUID) *gorm.DB {
	return ClassesRunningPaths(db, pathIDs).Scopes(OpenClasses)
}

// OpenClasses keeps, on a query joined to class_groups, the open classes.
func OpenClasses(q *gorm.DB) *gorm.DB {
	return q.Scopes(entityManagementModels.NotArchived("class_groups"))
}

// LabsRunInClasses are the labs of the path the classes still run: a live
// assignment of the path, not removed from it.
func LabsRunInClasses(db *gorm.DB, pathID uuid.UUID, classIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	var labs []uuid.UUID
	err := db.Model(&ScenarioAssignment{}).
		Where("learning_path_id = ? AND group_id IN ? AND is_active = ? AND removed_from_path = ?", pathID, classIDs, true, false).
		Pluck("scenario_id", &labs).Error
	running := map[uuid.UUID]bool{}
	for _, lab := range labs {
		running[lab] = true
	}
	return running, err
}

// ClassUsingPath is a class that runs a path, archived or not.
type ClassUsingPath struct {
	Name     string
	Archived bool
}

// ClassesUsingPath are the classes that run the path (ClassesRunningPaths),
// archived ones included: an archived class's history keeps its path. The
// path's delete check reads them.
func ClassesUsingPath(db *gorm.DB, pathID uuid.UUID) ([]ClassUsingPath, error) {
	var classes []ClassUsingPath
	err := ClassesRunningPaths(db, []uuid.UUID{pathID}).
		Distinct("class_groups.id", "class_groups.display_name AS name", "class_groups.archived_at IS NOT NULL AS archived").
		Order("class_groups.display_name").Scan(&classes).Error
	return classes, err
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
