// tests/payment/cardStopTerminals_test.go
//
// #703: an admin-assigned plan leaves a card subscription running, and the
// account page invites the user to stop it. Stopping it must not end the
// user's terminals while another subscription still entitles them.
package payment_tests

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"soli/formations/src/payment/models"
	"soli/formations/src/payment/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedRunningTerminal gives userID one running terminal and returns its session id.
func seedRunningTerminal(t *testing.T, db *gorm.DB, userID string) string {
	t.Helper()
	sessionID := uuid.NewString()
	require.NoError(t, db.Exec(
		`INSERT INTO terminals (id, session_id, user_id, name, state, expires_at) VALUES (?, ?, ?, ?, 'running', ?)`,
		uuid.NewString(), sessionID, userID, "term-card-stop", time.Now().Add(time.Hour),
	).Error)
	return sessionID
}

func terminalState(t *testing.T, db *gorm.DB, sessionID string) string {
	t.Helper()
	var state string
	require.NoError(t, db.Raw("SELECT state FROM terminals WHERE session_id = ?", sessionID).Scan(&state).Error)
	return state
}

// seedPlanPaidDirectly gives userID an active plan paid directly to Labinux.
func seedPlanPaidDirectly(t *testing.T, db *gorm.DB, userID string) {
	t.Helper()
	plan := seedPlan(t, db, models.SubscriptionPlan{Name: "Paid directly plan"})
	require.NoError(t, db.Create(&models.UserSubscription{
		UserID:             userID,
		SubscriptionPlanID: plan.ID,
		SubscriptionType:   "assigned",
		Status:             "active",
		PaidDirectly:       true,
		CurrentPeriodStart: time.Now(),
		CurrentPeriodEnd:   time.Now().AddDate(1, 0, 0),
	}).Error)
}

func TestCardSubscriptionDeletedWebhook_TerminalsFollowRemainingEntitlement(t *testing.T) {
	const secret = "whsec_test"
	cases := []struct {
		name           string
		paidDirectly   bool
		wantTerminalIn string
	}{
		{"a plan paid directly remains: terminals stay", true, "running"},
		{"nothing remains: terminals end", false, "revoked"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := freshTestDB(t)
			installStrictStripeSubscriptions(t, nil)
			router := newRouterWithRealService(t, db, secret)
			userID := "user_card_stop_" + uuid.NewString()
			card := seedUpgradeSubscription(t, db, userID, seedPlan(t, db, models.SubscriptionPlan{Name: "Card plan"}))
			if tc.paidDirectly {
				seedPlanPaidDirectly(t, db, userID)
			}
			sessionID := seedRunningTerminal(t, db, userID)

			payload := stripeEventPayload("evt_card_stop_"+uuid.NewString(), "customer.subscription.deleted",
				stripeSubscriptionJSON(*card.StripeSubscriptionID, *card.StripeCustomerID, "canceled", nil))
			w := httptest.NewRecorder()
			router.ServeHTTP(w, buildSignedWebhookRequest(t, payload, secret))

			require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
			assert.Equal(t, "cancelled", userSubscriptionStatus(t, db, card.ID))
			assert.Equal(t, tc.wantTerminalIn, terminalState(t, db, sessionID))
		})
	}
}

func TestMarkSubscriptionAsCancelled_TerminalsFollowRemainingEntitlement(t *testing.T) {
	cases := []struct {
		name           string
		paidDirectly   bool
		wantTerminalIn string
	}{
		{"a plan paid directly remains: terminals stay", true, "running"},
		{"nothing remains: terminals end", false, "revoked"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := freshTestDB(t)
			userID := "user_card_mark_" + uuid.NewString()
			card := seedUpgradeSubscription(t, db, userID, seedPlan(t, db, models.SubscriptionPlan{Name: "Card plan"}))
			if tc.paidDirectly {
				seedPlanPaidDirectly(t, db, userID)
			}
			sessionID := seedRunningTerminal(t, db, userID)

			require.NoError(t, services.NewStripeService(db).MarkSubscriptionAsCancelled(card))

			assert.Equal(t, "cancelled", userSubscriptionStatus(t, db, card.ID))
			assert.Equal(t, tc.wantTerminalIn, terminalState(t, db, sessionID))
		})
	}
}

// Stopping at period end is the stop dialog's default: Stripe sends
// customer.subscription.updated with canceled_at set while the subscription
// still runs. A plan paid directly next to it keeps the terminals alive.
func TestCardSubscriptionStoppingAtPeriodEnd_PlanPaidDirectlyRemains_TerminalsStay(t *testing.T) {
	const secret = "whsec_test"
	db := freshTestDB(t)
	installStrictStripeSubscriptions(t, nil)
	router := newRouterWithRealService(t, db, secret)
	userID := "user_card_period_end_" + uuid.NewString()
	card := seedUpgradeSubscription(t, db, userID, seedPlan(t, db, models.SubscriptionPlan{Name: "Card plan"}))
	seedPlanPaidDirectly(t, db, userID)
	sessionID := seedRunningTerminal(t, db, userID)

	object := strings.NewReplacer(
		`"cancel_at_period_end":false`, fmt.Sprintf(`"cancel_at_period_end":true,"canceled_at":%d`, time.Now().Unix()),
		`"object":"subscription_item"`, `"object":"subscription_item","price":{"id":"price_card_plan"}`,
	).Replace(stripeSubscriptionJSON(*card.StripeSubscriptionID, *card.StripeCustomerID, "active", nil))
	payload := stripeEventPayload("evt_card_period_end_"+uuid.NewString(), "customer.subscription.updated", object)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, buildSignedWebhookRequest(t, payload, secret))

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "running", terminalState(t, db, sessionID))
}
