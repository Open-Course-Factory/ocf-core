package payment_tests

// Following the public learning paths is for the paid plans (#713): the free
// plan still runs the public labs, one by one.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"soli/formations/src/payment/dto"
	"soli/formations/src/payment/models"
	"soli/formations/src/payment/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanFollowLearningPaths_FollowsThePlanThatAppliesInTheOrganization(t *testing.T) {
	db := freshTestDB(t)
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Découverte", IsDefaultFree: true})
	paying := seedPlan(t, db, models.SubscriptionPlan{Name: "Solo", PriceAmount: 990, Priority: 30, LearningPathsEnabled: true})

	cases := []struct {
		user string
		plan *models.SubscriptionPlan
		want bool
	}{
		{"free-user", free, false},
		{"paying-user", paying, true},
		{"no-plan-user", nil, false},
	}
	for _, c := range cases {
		if c.plan != nil {
			createUserSubscription(t, db, c.user, c.plan)
		}
		org := createTeamOrgWithoutSubscription(t, db, "org-of-"+c.user, c.user)
		assert.Equal(t, c.want, services.CanFollowLearningPaths(db, c.user, []string{"member"}, &org.ID), c.user)
	}
}

// The public paths belong to no organization, so they ask with none: a seat a
// school assigned, or the plan of an organization the learner belongs to, is
// still the plan that applies.
func TestCanFollowLearningPaths_WithNoOrganization_ReadsSeatsAndOrganizationPlans(t *testing.T) {
	db := freshTestDB(t)
	seat := seedPlan(t, db, models.SubscriptionPlan{Name: "Siège", PriceAmount: 1000, Priority: 15, BulkPurchasable: true, LearningPathsEnabled: true})
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Découverte", IsDefaultFree: true})
	seedAssignedLicence(t, db, "seated-learner", seat.ID, nil)
	createOrgWithSubscription(t, db, "school", "school-member", seat)
	createUserSubscription(t, db, "free-learner", free)

	assert.True(t, services.CanFollowLearningPaths(db, "seated-learner", []string{"member"}, nil))
	assert.True(t, services.CanFollowLearningPaths(db, "school-member", []string{"member"}, nil))
	assert.False(t, services.CanFollowLearningPaths(db, "free-learner", []string{"member"}, nil))
}

func TestCanFollowLearningPaths_AdministratorsPass(t *testing.T) {
	db := freshTestDB(t)

	assert.True(t, services.CanFollowLearningPaths(db, "platform-admin", []string{"administrator"}, nil))
}

// The plan form switches the flag on and off; a PATCH that does not name it
// leaves it as it was.
func TestSubscriptionPlan_LearningPathsCreatedAndPatchedEndToEnd(t *testing.T) {
	out, err := getSubscriptionPlanOps(t).ConvertDtoToModel(dto.CreateSubscriptionPlanInput{
		Name: "Path followers", PriceAmount: 1000, Currency: "eur", BillingInterval: "month", LearningPathsEnabled: true,
	})
	require.NoError(t, err)
	created, ok := out.(*models.SubscriptionPlan)
	require.True(t, ok, "converter must return *SubscriptionPlan, got %T", out)
	assert.True(t, created.LearningPathsEnabled)

	db := freshTestDB(t)
	registerSubscriptionPlanForScoping(t)
	withPaymentHooksRegistered(t)
	planID := seedEditablePlan(t, db)
	patch := func(body string) bool {
		r := subscriptionPlanEditRouter(db, "admin-1", []string{"administrator"})
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/subscription-plans/"+planID.String(), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusNoContent, w.Code, "body=%s", w.Body.String())
		var reloaded models.SubscriptionPlan
		require.NoError(t, db.First(&reloaded, "id = ?", planID).Error)
		return reloaded.LearningPathsEnabled
	}

	assert.True(t, patch(`{"learning_paths_enabled":true}`))
	assert.True(t, patch(`{"description":"Renamed offer"}`), "a PATCH without the flag keeps it")
	assert.False(t, patch(`{"learning_paths_enabled":false}`))
}

// A fresh environment seeds what the startup backfill leaves in production:
// every paid plan, learner seats included, follows paths; the free one does not.
func TestCatalogue_EveryPaidPlanFollowsLearningPathsAndTheFreeOneDoesNot(t *testing.T) {
	paid, err := services.PaidCatalogue()
	require.NoError(t, err)
	require.NotEmpty(t, paid)
	for _, plan := range paid {
		assert.True(t, plan.LearningPathsEnabled, plan.Name)
	}
	free, err := services.FreePlanTemplate()
	require.NoError(t, err)
	assert.False(t, free.LearningPathsEnabled)
}

// The front hides the paths for a plan without them.
func TestDerivePlanEntitlements_NamesLearningPaths(t *testing.T) {
	assert.Contains(t, services.DerivePlanEntitlements(&models.SubscriptionPlan{LearningPathsEnabled: true}), "learning_paths")
	assert.NotContains(t, services.DerivePlanEntitlements(&models.SubscriptionPlan{}), "learning_paths")
}
