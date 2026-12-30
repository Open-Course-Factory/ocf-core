// tests/payment/selfServicePlanGate_test.go
//
// #724: a plan off the catalogue (unlisted, such as a quote-only school plan,
// or retired) is assigned by a platform administrator. Nobody picks it for
// their own account by sending its id, and the refusal reads exactly like an
// unknown id.
package payment_tests

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"soli/formations/src/payment/models"
	paymentController "soli/formations/src/payment/routes"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedOffCatalogueFreeGroupPlans returns a free plan that grants classrooms but
// is unlisted, and the same plan on the catalogue but retired.
func seedOffCatalogueFreeGroupPlans(t *testing.T, db *gorm.DB) (unlisted, retired *models.SubscriptionPlan) {
	t.Helper()
	unlisted = seedPlan(t, db, models.SubscriptionPlan{Name: "Unlisted school plan", GroupManagementEnabled: true})
	retired = seedPlan(t, db, models.SubscriptionPlan{Name: "Retired team plan", GroupManagementEnabled: true, IsCatalog: true})
	require.NoError(t, db.Model(retired).Update("is_active", false).Error)
	return unlisted, retired
}

// postPersonalCheckout drives the real checkout endpoint, the one a user picks
// a personal plan with, as userID.
func postPersonalCheckout(t *testing.T, db *gorm.DB, userID string, planID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	ctrl := paymentController.NewSubscriptionController(db)
	r.POST("/checkout", func(c *gin.Context) { c.Set("userId", userID) }, ctrl.CreateCheckoutSession)
	body := `{"subscription_plan_id":"` + planID.String() + `","success_url":"https://x/ok","cancel_url":"https://x/ko"}`
	req, _ := http.NewRequest(http.MethodPost, "/checkout", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestPersonalCheckout_OffCatalogueFreePlan_RefusedLikeAnUnknownID(t *testing.T) {
	db := freshTestDB(t)
	userID := "learner"
	unlisted, retired := seedOffCatalogueFreeGroupPlans(t, db)

	unknown := postPersonalCheckout(t, db, userID, uuid.New())
	require.Equal(t, http.StatusNotFound, unknown.Code)

	for _, plan := range []*models.SubscriptionPlan{unlisted, retired} {
		w := postPersonalCheckout(t, db, userID, plan.ID)

		assert.Equal(t, unknown.Code, w.Code, "%s must be refused (body: %s)", plan.Name, w.Body.String())
		assert.Equal(t, unknown.Body.String(), w.Body.String(),
			"the refusal must not tell the caller that %s exists", plan.Name)
	}
	var subs int64
	require.NoError(t, db.Model(&models.UserSubscription{}).Where("user_id = ?", userID).Count(&subs).Error)
	assert.Zero(t, subs)
}

func TestPersonalCheckout_CatalogueFreePlan_StillActivates(t *testing.T) {
	db := freshTestDB(t)
	userID := "learner"
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Free personal plan", IsCatalog: true})

	w := postPersonalCheckout(t, db, userID, free.ID)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var sub models.UserSubscription
	require.NoError(t, db.First(&sub, "user_id = ?", userID).Error)
	assert.Equal(t, free.ID, sub.SubscriptionPlanID)
	assert.Equal(t, "active", sub.Status)
}

// TestUpgradeUserPlan_OffCataloguePlan_RefusedLikeAnUnknownID covers priced
// plans (unlisted, retired) and #724's own shape, the free group plans with no
// Stripe price: the gate answers before the "no Stripe price" 400 would.
func TestUpgradeUserPlan_OffCataloguePlan_RefusedLikeAnUnknownID(t *testing.T) {
	db := freshTestDB(t)
	stripeCalls := installUpgradeCapturingStripe(t)
	userID := "subscriber"
	current := activeStripePlan(t, db, "Listed plan")
	unlistedPriced := activeStripePlan(t, db, "Unlisted custom-price plan")
	require.NoError(t, db.Model(unlistedPriced).Update("is_catalog", false).Error)
	retiredPriced := activeStripePlan(t, db, "Retired plan")
	require.NoError(t, db.Model(retiredPriced).Update("is_active", false).Error)
	unlistedFree, retiredFree := seedOffCatalogueFreeGroupPlans(t, db)
	sub := seedUpgradeSubscription(t, db, userID, current)
	upgrade := func(planID uuid.UUID) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodPost, "/upgrade", upgradeBody(planID))
		req.Header.Set("Content-Type", "application/json")
		newUpgradeRouter(t, db, userID).ServeHTTP(w, req)
		return w
	}

	unknown := upgrade(uuid.New())
	require.Equal(t, http.StatusNotFound, unknown.Code)

	for _, plan := range []*models.SubscriptionPlan{unlistedPriced, retiredPriced, unlistedFree, retiredFree} {
		w := upgrade(plan.ID)

		assert.Equal(t, unknown.Code, w.Code, "%s must be refused (body: %s)", plan.Name, w.Body.String())
		assert.Equal(t, unknown.Body.String(), w.Body.String(),
			"the refusal must not tell the caller that %s exists", plan.Name)
	}
	assert.Zero(t, stripeCalls.count(), "Stripe must not be asked to switch to an off-catalogue price")
	var reloaded models.UserSubscription
	require.NoError(t, db.First(&reloaded, "id = ?", sub.ID).Error)
	assert.Equal(t, current.ID, reloaded.SubscriptionPlanID)
}
