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
// to this learner" (#713): a locked path they follow and still may read holds
// the lab, and they have no completed run (models.CompletedRuns) of the lab
// before it. "Before" is the nearest earlier lab that still resolves
// (models.LabsOnPath), so an archived or deleted lab holds nothing back.
// Progress is read from the runs, never stored. A class assignment open for
// the learner wins over the follow. nil when nothing keeps it.
func PathLockOf(db *gorm.DB, userID string, roles []string, scenarioID uuid.UUID) (*PathLock, error) {
	paths, err := lockedPathsFollowed(db, userID, roles)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	assigned, err := scenarioServices.OpenAssignmentReachesUser(db, userID, scenarioID)
	if err != nil {
		return nil, err
	}
	if assigned {
		return nil, nil // the class's assignment wins over the follow
	}
	for i := range paths {
		lock, err := lockOnPath(db, userID, &paths[i], scenarioID)
		if lock != nil || err != nil {
			return lock, err
		}
	}
	return nil, nil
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
