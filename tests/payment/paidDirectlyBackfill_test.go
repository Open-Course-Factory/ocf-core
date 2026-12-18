// tests/payment/paidDirectlyBackfill_test.go
//
// #700: PaidDirectly starts false, so the admin assignments that already
// exist are marked once: assigned and not from a batch of places.
package payment_tests

import (
	"testing"

	"soli/formations/src/initialization"
	"soli/formations/src/payment/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedSubscriptionForBackfill(t *testing.T, db *gorm.DB, subType string, batchID *uuid.UUID) uuid.UUID {
	t.Helper()
	plan := createTestPlan(t, "Plan "+uuid.NewString(), 0)
	sub := models.UserSubscription{UserID: uuid.NewString(), SubscriptionPlanID: plan.ID, SubscriptionType: subType, SubscriptionBatchID: batchID, Status: "active"}
	require.NoError(t, db.Create(&sub).Error)
	return sub.ID
}

func paidDirectly(t *testing.T, db *gorm.DB, id uuid.UUID) bool {
	t.Helper()
	var sub models.UserSubscription
	require.NoError(t, db.First(&sub, "id = ?", id).Error)
	return sub.PaidDirectly
}

func TestBackfillPaidDirectly_MarksOnlyAdminAssignments(t *testing.T) {
	db := freshTestDB(t)
	batch := uuid.New()
	adminAssigned := seedSubscriptionForBackfill(t, db, "assigned", nil)
	fromBatch := seedSubscriptionForBackfill(t, db, "assigned", &batch)
	personal := seedSubscriptionForBackfill(t, db, "personal", nil)

	initialization.BackfillPaidDirectly(db)

	assert.True(t, paidDirectly(t, db, adminAssigned))
	assert.False(t, paidDirectly(t, db, fromBatch), "a place from a batch is paid by its buyer")
	assert.False(t, paidDirectly(t, db, personal))
}

// An admin who unmarks a subscription must not find it marked again after
// the next restart.
func TestBackfillPaidDirectly_RunsOnce(t *testing.T) {
	db := freshTestDB(t)
	first := seedSubscriptionForBackfill(t, db, "assigned", nil)
	initialization.BackfillPaidDirectly(db)
	unmarked := seedSubscriptionForBackfill(t, db, "assigned", nil)

	initialization.BackfillPaidDirectly(db)

	assert.True(t, paidDirectly(t, db, first))
	assert.False(t, paidDirectly(t, db, unmarked))
}
