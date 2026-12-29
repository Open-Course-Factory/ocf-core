package scenarioHooks

import (
	"fmt"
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
	// Source says how the path reaches the learner: PathLockFromClass, which
	// they cannot leave, or PathLockFromFollow, which they can unfollow.
	Source string
}

const (
	PathLockFromClass  = "class"
	PathLockFromFollow = "follow"
)

// PathLockOf is the one answer to "does a learning path keep this lab closed
// to this learner" (#713): a locked path whose order applies to the launch
// (pathsOrderingTheLabs) holds the lab, and the learner has no completed run
// (models.CompletedRuns) of the lab before it. "Before" is the nearest earlier
// lab that still resolves (models.LabsOnPath), so an archived or deleted lab
// holds nothing back. Progress is read from the runs, never stored. The
// strictest path wins: any one holding the lab closes it. nil when nothing
// keeps it.
func PathLockOf(db *gorm.DB, userID string, roles []string, scenarioID uuid.UUID) (*PathLock, error) {
	locks, err := PathLocksOf(db, userID, roles, []uuid.UUID{scenarioID})
	return locks[scenarioID], err
}

// PathLocksOf is PathLockOf for each of scenarioIDs, in one query set for the
// whole list: the learner's catalogue reads it card by card. A lab is absent
// when nothing keeps it closed.
func PathLocksOf(db *gorm.DB, userID string, roles []string, scenarioIDs []uuid.UUID) (map[uuid.UUID]*PathLock, error) {
	ordering, err := pathsOrderingTheLabs(db, userID, roles, scenarioIDs)
	if err != nil || len(ordering) == 0 {
		return map[uuid.UUID]*PathLock{}, err
	}
	previous, err := previousLabsOnPaths(db, ordering)
	if err != nil {
		return nil, err
	}
	return locksOfLearner(db, userID, previous)
}

// orderingPaths are the locked paths whose order applies to a lab's launch,
// and how they reach the learner.
type orderingPaths struct {
	paths  []models.LearningPath
	source string
	// classIDs are, for a class's path, the classes that assign it: only the
	// labs they still run order the next (models.LabsRunInClasses).
	classIDs []uuid.UUID
}

// pathsOrderingTheLabs are, for each lab, the locked paths whose order
// applies to the learner's launch of it: the paths of its open assignments
// that reach them; when none reaches them, the locked paths they follow. A
// class assignment wins over a follow, never over the class's own path.
func pathsOrderingTheLabs(db *gorm.DB, userID string, roles []string, scenarioIDs []uuid.UUID) (map[uuid.UUID]orderingPaths, error) {
	assignments, err := scenarioServices.OpenAssignmentsReachingUser(db, userID, scenarioIDs)
	if err != nil {
		return nil, err
	}
	assigned := map[uuid.UUID][]uuid.UUID{} // lab: its class paths, none for a lab assigned on its own
	classesOf := map[uuid.UUID][]uuid.UUID{} // lab: the classes that assign it in a path
	var classPathIDs []uuid.UUID
	for _, a := range assignments {
		assigned[a.ScenarioID] = append(assigned[a.ScenarioID], pathIDsOf(a)...)
		classPathIDs = append(classPathIDs, pathIDsOf(a)...)
		if a.LearningPathID != nil && a.GroupID != nil {
			classesOf[a.ScenarioID] = append(classesOf[a.ScenarioID], *a.GroupID)
		}
	}
	classPaths, err := lockedPaths(db, classPathIDs)
	if err != nil {
		return nil, err
	}
	var followed []models.LearningPath
	if len(assigned) < len(scenarioIDs) {
		if followed, err = lockedPathsFollowed(db, userID, roles); err != nil {
			return nil, err
		}
	}
	ordering := map[uuid.UUID]orderingPaths{}
	for _, lab := range scenarioIDs {
		pathIDs, isAssigned := assigned[lab]
		switch {
		case isAssigned:
			ordering[lab] = orderingPaths{paths: pathsAmong(classPaths, pathIDs), source: PathLockFromClass, classIDs: classesOf[lab]}
		case len(followed) > 0:
			ordering[lab] = orderingPaths{paths: followed, source: PathLockFromFollow}
		}
	}
	return ordering, nil
}

func pathIDsOf(a models.ScenarioAssignment) []uuid.UUID {
	if a.LearningPathID == nil {
		return nil
	}
	return []uuid.UUID{*a.LearningPathID}
}

// pathsAmong are those of paths whose id is one of ids, in paths' order.
func pathsAmong(paths []models.LearningPath, ids []uuid.UUID) []models.LearningPath {
	var kept []models.LearningPath
	for _, path := range paths {
		if slices.Contains(ids, path.ID) {
			kept = append(kept, path)
		}
	}
	return kept
}

// heldBehind is a lab, the path ordering it, and the lab before it there.
type heldBehind struct {
	path     *models.LearningPath
	source   string
	previous uuid.UUID
}

// previousLabsOnPaths are, for each lab, the labs before it on the paths that
// order it, strictest first: the paths in their order.
func previousLabsOnPaths(db *gorm.DB, ordering map[uuid.UUID]orderingPaths) (map[uuid.UUID][]heldBehind, error) {
	var paths []models.LearningPath
	seen := map[uuid.UUID]bool{}
	for _, o := range ordering {
		for _, path := range o.paths {
			if !seen[path.ID] {
				seen[path.ID] = true
				paths = append(paths, path)
			}
		}
	}
	labsOf, err := models.LabsOnPaths(db, paths)
	if err != nil {
		return nil, err
	}
	labsByPath := map[uuid.UUID][]uuid.UUID{}
	for i, path := range paths {
		labsByPath[path.ID] = labsOf[i]
	}
	previous := map[uuid.UUID][]heldBehind{}
	running := runningLabsCache{db: db, read: map[string]map[uuid.UUID]bool{}}
	for lab, o := range ordering {
		for i := range o.paths {
			labs, err := labsOrderingFor(running, labsByPath[o.paths[i].ID], o, o.paths[i].ID, lab)
			if err != nil {
				return nil, err
			}
			if rank := slices.Index(labs, lab); rank > 0 { // on the path, and not its first lab
				previous[lab] = append(previous[lab], heldBehind{path: &o.paths[i], source: o.source, previous: labs[rank-1]})
			}
		}
	}
	return previous, nil
}

// labsOrderingFor are the path's labs that order the lab: all of them on a
// followed path; on a class's path, those its classes still run, so a lab the
// trainer switched off no longer holds the next one. The lab itself stays.
func labsOrderingFor(running runningLabsCache, labs []uuid.UUID, o orderingPaths, pathID, lab uuid.UUID) ([]uuid.UUID, error) {
	if o.source != PathLockFromClass {
		return labs, nil
	}
	run, err := running.of(pathID, o.classIDs)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(labs), func(id uuid.UUID) bool { return id != lab && !run[id] }), nil
}

// runningLabsCache reads models.LabsRunInClasses once per path and classes,
// for a page of labs.
type runningLabsCache struct {
	db   *gorm.DB
	read map[string]map[uuid.UUID]bool
}

func (c runningLabsCache) of(pathID uuid.UUID, classIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	key := fmt.Sprint(pathID, classIDs)
	if run, known := c.read[key]; known {
		return run, nil
	}
	run, err := models.LabsRunInClasses(c.db, pathID, classIDs)
	c.read[key] = run
	return run, err
}

// locksOfLearner keeps, for each lab, the first path whose previous lab the
// learner has not completed.
func locksOfLearner(db *gorm.DB, userID string, previous map[uuid.UUID][]heldBehind) (map[uuid.UUID]*PathLock, error) {
	var previousIDs []uuid.UUID
	for _, held := range previous {
		for _, h := range held {
			previousIDs = append(previousIDs, h.previous)
		}
	}
	locks := map[uuid.UUID]*PathLock{}
	if len(previousIDs) == 0 {
		return locks, nil
	}
	completed, err := labsCompletedBy(db, userID, previousIDs)
	if err != nil {
		return nil, err
	}
	var titled []models.Scenario
	if err := db.Select("id", "title").Where("id IN ?", previousIDs).Find(&titled).Error; err != nil {
		return nil, err
	}
	for lab, held := range previous {
		for _, h := range held {
			if slices.Contains(completed, h.previous) {
				continue
			}
			lock := &PathLock{PathID: h.path.ID, PathTitle: h.path.Title, Source: h.source}
			if i := slices.IndexFunc(titled, func(s models.Scenario) bool { return s.ID == h.previous }); i >= 0 {
				lock.PreviousLab = titled[i]
			}
			locks[lab] = lock
			break
		}
	}
	return locks, nil
}

// labsCompletedBy are those of labIDs the learner completed, before following
// a path or after.
func labsCompletedBy(db *gorm.DB, userID string, labIDs []uuid.UUID) ([]uuid.UUID, error) {
	var completed []uuid.UUID
	err := db.Model(&models.ScenarioSession{}).Scopes(models.CompletedRuns).
		Where("scenario_sessions.user_id = ? AND scenario_sessions.scenario_id IN ?", userID, labIDs).
		Distinct().Pluck("scenario_sessions.scenario_id", &completed).Error
	return completed, err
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

// locksOnPath is the lock a class's path puts on the lab for each of the
// class's learners, in one query set: those without a completed run of the lab
// before it are held.
func locksOnPath(db *gorm.DB, learners []string, path models.LearningPath, classID, scenarioID uuid.UUID) (map[string]*PathLock, error) {
	locks := map[string]*PathLock{}
	ordering := orderingPaths{paths: []models.LearningPath{path}, source: PathLockFromClass, classIDs: []uuid.UUID{classID}}
	previous, err := previousLabsOnPaths(db, map[uuid.UUID]orderingPaths{scenarioID: ordering})
	held := previous[scenarioID]
	if err != nil || len(held) == 0 || len(learners) == 0 {
		return locks, err
	}
	completed, err := learnersWhoCompleted(db, learners, held[0].previous)
	if err != nil {
		return nil, err
	}
	lock := &PathLock{PathID: path.ID, PathTitle: path.Title, Source: PathLockFromClass}
	if err := db.Select("id", "title").First(&lock.PreviousLab, "id = ?", held[0].previous).Error; err != nil {
		return nil, err
	}
	for _, learner := range learners {
		if !slices.Contains(completed, learner) {
			locks[learner] = lock
		}
	}
	return locks, nil
}

// learnersWhoCompleted are those of learners with a completed run of the lab,
// before following the path or after.
func learnersWhoCompleted(db *gorm.DB, learners []string, labID uuid.UUID) ([]string, error) {
	var completed []string
	err := db.Model(&models.ScenarioSession{}).Scopes(models.CompletedRuns).
		Where("scenario_sessions.user_id IN ? AND scenario_sessions.scenario_id = ?", learners, labID).
		Distinct().Pluck("scenario_sessions.user_id", &completed).Error
	return completed, err
}

// ClassPathLocks is PathLockOf for the learners of a class, on the class's
// own path, in one query set for the whole class. The class's assignment of
// the lab wins over its learners' follows, so its path is the one that
// orders the lab for them. A learner is absent when nothing holds them.
func ClassPathLocks(db *gorm.DB, classID, scenarioID uuid.UUID, learners []string) (map[string]*PathLock, error) {
	var pathIDs []uuid.UUID
	if err := db.Model(&models.ScenarioAssignment{}).
		Where("group_id = ? AND scenario_id = ? AND learning_path_id IS NOT NULL AND is_active = ?", classID, scenarioID, true).
		Pluck("learning_path_id", &pathIDs).Error; err != nil {
		return nil, err
	}
	paths, err := lockedPaths(db, pathIDs)
	if err != nil || len(paths) == 0 {
		return map[string]*PathLock{}, err
	}
	return locksOnPath(db, learners, paths[0], classID, scenarioID)
}
