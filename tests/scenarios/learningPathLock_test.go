package scenarios_test

// A locked learning path (#713) opens its labs in order to its followers:
// lab N waits for the follower to complete lab N-1.

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

// seedRunOfLab gives userID a run of the lab in status, a preview or not.
func seedRunOfLab(t *testing.T, db *gorm.DB, labID uuid.UUID, userID, status string, preview bool) {
	t.Helper()
	require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: labID, UserID: userID, Status: status,
		IsPreview: preview, StartedAt: time.Now()}).Error)
}

// followPath records that userID follows the path.
func followPath(t *testing.T, db *gorm.DB, userID string, pathID uuid.UUID) models.LearningPathFollow {
	t.Helper()
	follow := models.LearningPathFollow{UserID: userID, LearningPathID: pathID}
	require.NoError(t, db.Create(&follow).Error)
	return follow
}

type lockedPathFixture struct {
	db                  *gorm.DB
	first, second, last models.Scenario
	path                models.LearningPath
}

// newLockedPathFixture is a public locked path of three labs that
// solo-learner, whose plan follows paths, follows.
func newLockedPathFixture(t *testing.T) lockedPathFixture {
	t.Helper()
	db := freshTestDB(t)
	f := lockedPathFixture{db: db, first: publicLab(t, db, "first"), second: publicLab(t, db, "second"), last: publicLab(t, db, "last")}
	f.path = seedLearningPath(t, db, models.LearningPath{Title: "Linux basics", IsPublic: true, LockedOrder: true,
		ScenarioIDs: []uuid.UUID{f.first.ID, f.second.ID, f.last.ID}})
	subscribeToPathsPlan(t, db, "solo-learner", true)
	followPath(t, db, "solo-learner", f.path.ID)
	return f
}

func (f lockedPathFixture) lockOn(t *testing.T, lab models.Scenario) *scenarioHooks.PathLock {
	t.Helper()
	lock, err := scenarioHooks.PathLockOf(f.db, "solo-learner", asMember, lab.ID)
	require.NoError(t, err)
	return lock
}

// Lab 2 waits for lab 1; a preview or an unfinished run of lab 1 does not
// count, a completed one opens lab 2, and lab 3 then waits for lab 2.
func TestPathLock_LabWaitsForThePreviousOneCompleted(t *testing.T) {
	f := newLockedPathFixture(t)
	assert.Nil(t, f.lockOn(t, f.first), "the first lab is open")
	seedRunOfLab(t, f.db, f.first.ID, "solo-learner", "completed", true)
	seedRunOfLab(t, f.db, f.first.ID, "solo-learner", "active", false)

	lock := f.lockOn(t, f.second)
	require.NotNil(t, lock)
	assert.Equal(t, f.path.ID, lock.PathID)
	assert.Equal(t, f.first.ID, lock.PreviousLab.ID)
	assert.Equal(t, "first", lock.PreviousLab.Title)

	seedRunOfLab(t, f.db, f.first.ID, "solo-learner", "completed", false)
	assert.Nil(t, f.lockOn(t, f.second))
	require.NotNil(t, f.lockOn(t, f.last))
	assert.Equal(t, f.second.ID, f.lockOn(t, f.last).PreviousLab.ID)
}
