package scenarioHooks

import (
	"slices"

	"soli/formations/src/scenarios/models"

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
// Progress is read from the runs, never stored. nil when nothing keeps it.
func PathLockOf(db *gorm.DB, userID string, roles []string, scenarioID uuid.UUID) (*PathLock, error) {
	paths, err := lockedPathsFollowed(db, userID, roles)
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

// lockedPathsFollowed are the locked paths userID follows and still may read:
// a path they lost, to a plan or a deletion, holds nothing back.
func lockedPathsFollowed(db *gorm.DB, userID string, roles []string) ([]models.LearningPath, error) {
	followed := db.Model(&models.LearningPathFollow{}).Select("learning_path_id").Where("user_id = ?", userID)
	var paths []models.LearningPath
	err := ReadableLearningPaths(db, userID, roles).
		Where("learning_paths.locked_order = ? AND learning_paths.id IN (?)", true, followed).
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
