// tests/payment/adminAssignSubscription_test.go
// Tests for the AdminAssignSubscription service method.
// These tests verify that admin-assigned subscriptions are created correctly,
// default duration is applied, existing subscriptions are replaced, etc.
package payment_tests

import (
	"testing"
	"time"

	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/payment/models"
	"soli/formations/src/payment/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// createTestPlan creates a subscription plan for testing admin assignment.
// Uses RequiredRole="" to avoid Casdoor/Casbin calls during tests.
func createTestPlan(t *testing.T, name string, priceAmount int64) *models.SubscriptionPlan {
	t.Helper()
	plan := &models.SubscriptionPlan{
		BaseModel:       entityManagementModels.BaseModel{ID: uuid.New()},
		Name:            name,
		Description:     "Test plan for admin assign tests",
		PriceAmount:     priceAmount,
		Currency:        "eur",
		BillingInterval: "month",
		IsActive:        true,
		RequiredRole:    "", // Empty to avoid Casdoor calls in tests
	}
	err := sharedTestDB.Create(plan).Error
	require.NoError(t, err, "Failed to create test plan %q", name)
	return plan
}

func TestAdminAssignSubscription_ValidInput_CreatesSubscription(t *testing.T) {
	db := freshTestDB(t)
	plan := createTestPlan(t, "Pro Plan", 1200)
	svc := services.NewSubscriptionService(db)

	userID := uuid.New().String()
	sub, err := svc.AdminAssignSubscription(userID, plan.ID, 30, "")
	require.NoError(t, err, "Admin assign should succeed with valid input")
	require.NotNil(t, sub)

	assert.Equal(t, userID, sub.UserID)
	assert.Equal(t, plan.ID, sub.SubscriptionPlanID)
	assert.Equal(t, "active", sub.Status)
	assert.False(t, sub.CurrentPeriodStart.IsZero(), "Period start should be set")
	assert.False(t, sub.CurrentPeriodEnd.IsZero(), "Period end should be set")

	// Verify the period is approximately 30 days
	expectedEnd := sub.CurrentPeriodStart.AddDate(0, 0, 30)
	assert.WithinDuration(t, expectedEnd, sub.CurrentPeriodEnd, time.Minute,
		"Period end should be 30 days after start")
}

func TestAdminAssignSubscription_DefaultDuration_365Days(t *testing.T) {
	db := freshTestDB(t)
	plan := createTestPlan(t, "Default Duration Plan", 0)
	svc := services.NewSubscriptionService(db)

	userID := uuid.New().String()
	sub, err := svc.AdminAssignSubscription(userID, plan.ID, 0, "")
	require.NoError(t, err, "Admin assign with durationDays=0 should default to 365")
	require.NotNil(t, sub)

	// Verify the period is approximately 365 days
	expectedEnd := sub.CurrentPeriodStart.AddDate(0, 0, 365)
	assert.WithinDuration(t, expectedEnd, sub.CurrentPeriodEnd, time.Minute,
		"Duration should default to 365 days when durationDays=0")
}

func TestAdminAssignSubscription_InvalidPlan_ReturnsError(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewSubscriptionService(db)

	userID := uuid.New().String()
	fakePlanID := uuid.New() // Non-existent plan

	sub, err := svc.AdminAssignSubscription(userID, fakePlanID, 30, "")
	assert.Error(t, err, "Should fail with non-existent plan ID")
	assert.Nil(t, sub)
	assert.Contains(t, err.Error(), "invalid plan ID")
}

func TestAdminAssignSubscription_ExistingSubscription_ReplacesOld(t *testing.T) {
	db := freshTestDB(t)
	plan := createTestPlan(t, "Replace Test Plan", 1200)
	svc := services.NewSubscriptionService(db)

	userID := uuid.New().String()

	// Create the first subscription
	firstSub, err := svc.AdminAssignSubscription(userID, plan.ID, 30, "admin-test-user")
	require.NoError(t, err)
	require.NotNil(t, firstSub)
	firstSubID := firstSub.ID

	// Assign a new subscription — the old one should be replaced
	secondSub, err := svc.AdminAssignSubscription(userID, plan.ID, 60, "admin-test-user")
	require.NoError(t, err)
	require.NotNil(t, secondSub)

	// Verify the new subscription is active
	assert.Equal(t, "active", secondSub.Status)
	assert.NotEqual(t, firstSubID, secondSub.ID, "Should be a new subscription, not the same one")

	// Verify the old subscription was marked as replaced
	var oldSub models.UserSubscription
	err = db.Unscoped().First(&oldSub, "id = ?", firstSubID).Error
	require.NoError(t, err, "Should find the old subscription")
	assert.Equal(t, "replaced", oldSub.Status, "Old subscription should have status 'replaced'")
	assert.NotNil(t, oldSub.CancelledAt, "Old subscription should have CancelledAt set")
}

func TestAdminAssignSubscription_SubscriptionType_IsAssigned(t *testing.T) {
	db := freshTestDB(t)
	plan := createTestPlan(t, "Type Test Plan", 500)
	svc := services.NewSubscriptionService(db)

	userID := uuid.New().String()
	sub, err := svc.AdminAssignSubscription(userID, plan.ID, 90, "")
	require.NoError(t, err)
	require.NotNil(t, sub)

	assert.Equal(t, "assigned", sub.SubscriptionType,
		"Admin-assigned subscriptions should have type 'assigned'")
}

func TestAdminAssignSubscription_DurationExceedsMax_ReturnsError(t *testing.T) {
	db := freshTestDB(t)
	plan := createTestPlan(t, "Max Duration Plan", 1200)
	svc := services.NewSubscriptionService(db)

	userID := uuid.New().String()

	// Pass an absurdly large duration — 999999 days (about 2739 years)
	sub, err := svc.AdminAssignSubscription(userID, plan.ID, 999999, "")

	assert.Error(t, err, "Should reject unreasonably large durations (no upper bound validation)")
	assert.Nil(t, sub, "No subscription should be created for invalid duration")
}

func TestAdminAssignSubscription_NonExistentUser_ReturnsError(t *testing.T) {
	db := freshTestDB(t)
	plan := createTestPlan(t, "User Validation Plan", 1200)
	svc := services.NewSubscriptionService(db)

	// Override the user lookup function to simulate Casdoor returning nil (user not found)
	svc.SetUserLookupFunc(func(userID string) (any, error) {
		return nil, nil // No error, but user is nil = user does not exist
	})

	nonExistentUserID := uuid.New().String()
	sub, err := svc.AdminAssignSubscription(nonExistentUserID, plan.ID, 30, "admin-user")

	assert.Error(t, err, "Should fail when target user does not exist in Casdoor")
	assert.Nil(t, sub, "No subscription should be created for non-existent user")
	assert.Contains(t, err.Error(), "user not found",
		"Error message should indicate user was not found")
}

func TestAdminAssignSubscription_ExistingUser_Succeeds(t *testing.T) {
	db := freshTestDB(t)
	plan := createTestPlan(t, "Existing User Plan", 1200)
	svc := services.NewSubscriptionService(db)

	// Override the user lookup function to simulate Casdoor returning a valid user
	svc.SetUserLookupFunc(func(userID string) (any, error) {
		return &struct{ Name string }{Name: "Test User"}, nil
	})

	userID := uuid.New().String()
	sub, err := svc.AdminAssignSubscription(userID, plan.ID, 30, "admin-user")

	require.NoError(t, err, "Should succeed when target user exists in Casdoor")
	require.NotNil(t, sub)
	assert.Equal(t, userID, sub.UserID)
	assert.Equal(t, "active", sub.Status)
}

// #700: a plan an admin assigns is paid to Labinux outside the platform, so
// the account page must show it as paid directly, never as free.
func TestAdminAssignSubscription_MarksSubscriptionPaidDirectly(t *testing.T) {
	db := freshTestDB(t)
	plan := createTestPlan(t, "Contract Plan", 0)
	svc := services.NewSubscriptionService(db)

	sub, err := svc.AdminAssignSubscription(uuid.New().String(), plan.ID, 30, "")
	require.NoError(t, err)

	var stored models.UserSubscription
	require.NoError(t, db.First(&stored, "id = ?", sub.ID).Error)
	assert.True(t, stored.PaidDirectly)
}

// #700: the account page reads paid_directly from the subscription it is served.
func TestUserSubscriptionToDTO_ExposesPaidDirectly(t *testing.T) {
	out := services.UserSubscriptionToDTO(&models.UserSubscription{PaidDirectly: true})

	assert.True(t, out.PaidDirectly)
}

// #703: an admin cannot stop a card subscription in Stripe from here, so
// marking it replaced would keep charging the user for a plan they no longer
// get. The card subscription stays active next to the assigned one; the
// account page warns the user, who can stop it there.
func TestAdminAssignSubscription_CardSubscription_KeepsItActive(t *testing.T) {
	db := freshTestDB(t)
	cardPlan := createTestPlan(t, "Card Plan", 1200)
	assignedPlan := createTestPlan(t, "Assigned Plan", 0)
	svc := services.NewSubscriptionService(db)

	userID := uuid.New().String()
	stripeSubID := "sub_card_" + uuid.NewString()
	cardSub := &models.UserSubscription{
		UserID:               userID,
		SubscriptionPlanID:   cardPlan.ID,
		SubscriptionType:     "personal",
		StripeSubscriptionID: &stripeSubID,
		Status:               "active",
		CurrentPeriodStart:   time.Now(),
		CurrentPeriodEnd:     time.Now().AddDate(0, 1, 0),
	}
	require.NoError(t, db.Create(cardSub).Error)

	assigned, err := svc.AdminAssignSubscription(userID, assignedPlan.ID, 0, "admin-test-user")
	require.NoError(t, err)

	var storedCard models.UserSubscription
	require.NoError(t, db.First(&storedCard, "id = ?", cardSub.ID).Error)
	assert.Equal(t, "active", storedCard.Status, "the card subscription keeps running")
	assert.Nil(t, storedCard.CancelledAt)

	all, err := svc.GetAllActiveUserSubscriptions(userID)
	require.NoError(t, err)
	var ids []uuid.UUID
	for _, sub := range all {
		ids = append(ids, sub.ID)
	}
	assert.ElementsMatch(t, []uuid.UUID{cardSub.ID, assigned.ID}, ids)
}

// #703: the card subscription stays next to the assigned one, yet the user gets
// the assigned plan even when the card plan ranks higher: the effective plan
// and role sync read the newest entitling subscription.
func TestAdminAssignSubscription_CardSubscriptionOnHigherPlan_AssignedPlanStillApplies(t *testing.T) {
	db := freshTestDB(t)
	cardPlan := createTestPlan(t, "Higher Card Plan", 4900)
	require.NoError(t, db.Model(cardPlan).Update("priority", 100).Error)
	assignedPlan := createTestPlan(t, "Lower Assigned Plan", 0)
	svc := services.NewSubscriptionService(db)

	userID := uuid.New().String()
	stripeSubID := "sub_card_" + uuid.NewString()
	require.NoError(t, db.Create(&models.UserSubscription{
		UserID:               userID,
		SubscriptionPlanID:   cardPlan.ID,
		SubscriptionType:     "personal",
		StripeSubscriptionID: &stripeSubID,
		Status:               "active",
		CurrentPeriodStart:   time.Now(),
		CurrentPeriodEnd:     time.Now().AddDate(0, 1, 0),
	}).Error)

	assigned, err := svc.AdminAssignSubscription(userID, assignedPlan.ID, 0, "admin-test-user")
	require.NoError(t, err)

	active, err := svc.GetActiveUserSubscription(userID)
	require.NoError(t, err)
	assert.Equal(t, assigned.ID, active.ID)
}

// #703: a seat from a batch belongs to its purchaser, who keeps paying for it.
// Admin-assign leaves it alone; the user simply holds both.
func TestAdminAssignSubscription_BatchSeat_KeepsItActive(t *testing.T) {
	db := freshTestDB(t)
	seatPlan := createTestPlan(t, "Seat Plan", 900)
	assignedPlan := createTestPlan(t, "Assigned Plan", 0)
	svc := services.NewSubscriptionService(db)

	purchaserID := uuid.New().String()
	batch := &models.SubscriptionBatch{
		BaseModel:            entityManagementModels.BaseModel{ID: uuid.New()},
		PurchaserUserID:      purchaserID,
		SubscriptionPlanID:   seatPlan.ID,
		StripeSubscriptionID: "sub_batch_" + uuid.NewString(),
		TotalQuantity:        1,
		AssignedQuantity:     1,
		Status:               "active",
		CurrentPeriodStart:   time.Now(),
		CurrentPeriodEnd:     time.Now().AddDate(0, 1, 0),
	}
	require.NoError(t, db.Create(batch).Error)

	userID := uuid.New().String()
	seat := &models.UserSubscription{
		UserID:              userID,
		PurchaserUserID:     &purchaserID,
		SubscriptionBatchID: &batch.ID,
		SubscriptionPlanID:  seatPlan.ID,
		SubscriptionType:    "assigned",
		Status:              "active",
		CurrentPeriodStart:  time.Now(),
		CurrentPeriodEnd:    time.Now().AddDate(0, 1, 0),
	}
	require.NoError(t, db.Create(seat).Error)

	_, err := svc.AdminAssignSubscription(userID, assignedPlan.ID, 0, "admin-test-user")
	require.NoError(t, err)

	var storedSeat models.UserSubscription
	require.NoError(t, db.First(&storedSeat, "id = ?", seat.ID).Error)
	assert.Equal(t, "active", storedSeat.Status, "the purchaser's seat stays with the user")
	assert.Nil(t, storedSeat.CancelledAt)
}
