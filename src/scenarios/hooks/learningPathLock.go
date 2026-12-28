package scenarioHooks

import (
	"slices"

	"soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PathLock is why a learning path keeps a lab closed to a learner: the lab
// before it on the path, which they have not completed.
type PathLock struct {
	PathID      uuid.UUID
	PathTitle   string
	PreviousLab models.Scenario
}

// PathLockOf is the one answer to "does a learning path keep this lab closed
// to this learner" (#713): a locked path whose order applies to the launch
// (pathsOrderingTheLab) holds the lab, and the learner has no completed run
// (models.CompletedRuns) of the lab before it. "Before" is the nearest earlier
// lab that still resolves (models.LabsOnPath), so an archived or deleted lab
// holds nothing back. Progress is read from the runs, never stored. The
// strictest path wins: any one holding the lab closes it. nil when nothing
// keeps it.
func PathLockOf(db *gorm.DB, userID string, roles []string, scenarioID uuid.UUID) (*PathLock, error) {
	paths, err := pathsOrderingTheLab(db, userID, roles, scenarioID)
	if err != nil {
		return nil, err
	}
	for i := range paths {
		lock, err := lockOnPath(db, userID, &paths[i], scenarioID)
		if lock != nil || err != nil {
			return lock, err
		}
	}
	return nil, nil
}

// pathsOrderingTheLab are the locked paths whose order applies to the
// learner's launch of the lab: the paths of its open assignments that reach
// them; when none reaches them, the locked paths they follow. A class
// assignment wins over a follow, never over the class's own path.
func pathsOrderingTheLab(db *gorm.DB, userID string, roles []string, scenarioID uuid.UUID) ([]models.LearningPath, error) {
	assignments, err := scenarioServices.OpenAssignmentsReachingUser(db, userID, scenarioID)
	if err != nil {
		return nil, err
	}
	if len(assignments) == 0 {
		return lockedPathsFollowed(db, userID, roles)
	}
	var classPathIDs []uuid.UUID
	for _, a := range assignments {
		if a.LearningPathID != nil {
			classPathIDs = append(classPathIDs, *a.LearningPathID)
		}
	}
	return lockedPaths(db, classPathIDs)
}

// lockedPaths are those of ids in locked order, oldest first. A class's path
// holds its learners whether or not they may read it.
func lockedPaths(db *gorm.DB, ids []uuid.UUID) ([]models.LearningPath, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var paths []models.LearningPath
	err := db.Where("id IN ? AND locked_order = ?", ids, true).Order("created_at, id").Find(&paths).Error
	return paths, err
}

// lockedPathsFollowed are the locked paths userID follows and still may read,
// oldest first: a path they lost, to a plan or a deletion, holds nothing
// back. The follows are read first, so a learner who follows no locked path
// costs no plan resolution, which the reader scope needs.
func lockedPathsFollowed(db *gorm.DB, userID string, roles []string) ([]models.LearningPath, error) {
	var followedIDs []uuid.UUID
	if err := db.Model(&models.LearningPath{}).
		Joins("JOIN learning_path_follows lpf ON lpf.learning_path_id = learning_paths.id AND lpf.deleted_at IS NULL").
		Where("lpf.user_id = ? AND learning_paths.locked_order = ?", userID, true).
		Pluck("learning_paths.id", &followedIDs).Error; err != nil {
		return nil, err
	}
	if len(followedIDs) == 0 {
		return nil, nil
	}
	var paths []models.LearningPath
	err := ReadableLearningPaths(db, userID, roles).
		Where("learning_paths.id IN ?", followedIDs).
		Order("learning_paths.created_at, learning_paths.id").
		Find(&paths).Error
	return paths, err
}

// lockOnPath is the lock one path puts on the lab, nil when it puts none.
func lockOnPath(db *gorm.DB, userID string, path *models.LearningPath, scenarioID uuid.UUID) (*PathLock, error) {
	labs, err := models.LabsOnPath(db, path)
	if err != nil {
		return nil, err
	}
	rank := slices.Index(labs, scenarioID)
	if rank <= 0 {
		return nil, nil // not on the path, or its first lab
	}
	previous := labs[rank-1]
	if done, err := completedLab(db, userID, previous); done || err != nil {
		return nil, err
	}
	lock := &PathLock{PathID: path.ID, PathTitle: path.Title}
	err = db.Select("id", "title").First(&lock.PreviousLab, "id = ?", previous).Error
	return lock, err
}

// completedLab says whether userID has completed the lab, before following
// the path or after.
func completedLab(db *gorm.DB, userID string, labID uuid.UUID) (bool, error) {
	var completed int64
	err := db.Model(&models.ScenarioSession{}).Scopes(models.CompletedRuns).
		Where("scenario_sessions.user_id = ? AND scenario_sessions.scenario_id = ?", userID, labID).
		Count(&completed).Error
	return completed > 0, err
}
