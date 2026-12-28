package payment_tests

// #713 adds LearningPathsEnabled with a default of false. The startup backfill
// gives it, once, to every plan but the default free one, learner seats
// included.

import (
	"testing"

	"soli/formations/src/initialization"
	"soli/formations/src/payment/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func followsPaths(t *testing.T, db *gorm.DB, id uuid.UUID) bool {
	t.Helper()
	var plan models.SubscriptionPlan
	require.NoError(t, db.Where("id = ?", id).First(&plan).Error)
	return plan.LearningPathsEnabled
}

func TestLearningPathsBackfill_GivesEveryPlanButTheFreeOneLearningPaths(t *testing.T) {
	db := freshTestDB(t)
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Découverte", IsDefaultFree: true})
	paying := seedPlan(t, db, models.SubscriptionPlan{Name: "Solo", PriceAmount: 990})
	seat := seedPlan(t, db, models.SubscriptionPlan{Name: "Siège", PriceAmount: 1000, BulkPurchasable: true})

	initialization.BackfillLearningPaths(db)

	assert.False(t, followsPaths(t, db, free.ID))
	assert.True(t, followsPaths(t, db, paying.ID))
	assert.True(t, followsPaths(t, db, seat.ID), "a learner seat follows paths")
}

// Seeds once: a plan an administrator switched off stays off after a restart.
func TestLearningPathsBackfill_DoesNotFightTheAdministrator(t *testing.T) {
	db := freshTestDB(t)
	keep := seedPlan(t, db, models.SubscriptionPlan{Name: "Formateur", PriceAmount: 1990})
	switchedOff := seedPlan(t, db, models.SubscriptionPlan{Name: "Solo", PriceAmount: 990})
	initialization.BackfillLearningPaths(db)
	require.NoError(t, db.Model(switchedOff).Update("learning_paths_enabled", false).Error)

	initialization.BackfillLearningPaths(db)

	assert.False(t, followsPaths(t, db, switchedOff.ID))
	assert.True(t, followsPaths(t, db, keep.ID))
}
