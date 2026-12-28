// tests/auth/learningPathFollowErasure_test.go
//
// The learning paths a user follows (#713) are personal data: erasing an
// account erases its follows and leaves other users' alone.
package auth_tests

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioModels "soli/formations/src/scenarios/models"
)

func TestDeleteMyAccount_ErasesLearningPathFollows(t *testing.T) {
	db := setupDeleteMyAccountDB(t)
	userID, otherID := newUserID(), newUserID()
	path := uuid.New()
	require.NoError(t, db.Create(&scenarioModels.LearningPathFollow{UserID: userID, LearningPathID: path}).Error)
	require.NoError(t, db.Create(&scenarioModels.LearningPathFollow{UserID: otherID, LearningPathID: path}).Error)

	casdoorMock, helperMock, _ := happyMocks(userID)
	require.NoError(t, composedUserDeletionService(db, casdoorMock, helperMock).DeleteMyAccount(userID))

	var erased, kept int64
	require.NoError(t, db.Unscoped().Model(&scenarioModels.LearningPathFollow{}).Where("user_id = ?", userID).Count(&erased).Error)
	require.NoError(t, db.Model(&scenarioModels.LearningPathFollow{}).Where("user_id = ?", otherID).Count(&kept).Error)
	assert.Zero(t, erased, "the erased account's follows are gone, soft-deleted rows included")
	assert.EqualValues(t, 1, kept, "other users' follows stay")
}
