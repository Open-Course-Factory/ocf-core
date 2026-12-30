// tests/payment/pricingPreviewScope_test.go
//
// #731: GET /subscription-plans/pricing-preview needs no login and answered with
// the name and price of ANY plan by id, bespoke contract plans and hidden seat
// plans included. It must answer only for a plan the caller may see, with the
// same 404 as an unknown id for the rest.
//
// The router mounts the real SubscriptionPlanRoutes, so the identification
// middleware the production route runs is the one under test. The bearer token
// is taken verbatim as the caller's user id.
package payment_tests

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"soli/formations/src/auth/casdoor"
	"soli/formations/src/auth/mocks"
	sqldb "soli/formations/src/db"
	paymentController "soli/formations/src/payment/routes"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

func pricingPreviewRouter(t *testing.T, db *gorm.DB, rolesByUser map[string][]string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	registerSubscriptionPlanForScoping(t)

	prevDB, prevParser, prevEnforcer := sqldb.DB, casdoor.JwtTokenParser, casdoor.Enforcer
	t.Cleanup(func() { sqldb.DB, casdoor.JwtTokenParser, casdoor.Enforcer = prevDB, prevParser, prevEnforcer })
	sqldb.DB = db
	casdoor.JwtTokenParser = func(token string) (*casdoorsdk.Claims, error) {
		return &casdoorsdk.Claims{User: casdoorsdk.User{Id: token}}, nil
	}
	enforcer := mocks.NewMockEnforcer()
	enforcer.GetRolesForUserFunc = func(user string) ([]string, error) {
		if roles, ok := rolesByUser[user]; ok {
			return roles, nil
		}
		return []string{"member"}, nil
	}
	casdoor.Enforcer = enforcer

	r := gin.New()
	paymentController.SubscriptionPlanRoutes(r.Group("/api/v1"), db)
	return r
}

func previewPlanAs(r *gin.Engine, userID string, planID uuid.UUID) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/subscription-plans/pricing-preview?quantity=3&subscription_plan_id="+planID.String(), nil)
	if userID != "" {
		req.Header.Set("Authorization", "Bearer "+userID)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestPricingPreview_AnonymousOnHiddenPlan_AnswersLikeAnUnknownID(t *testing.T) {
	db := freshTestDB(t)
	r := pricingPreviewRouter(t, db, nil)
	hidden := seedHiddenPlan(t, db, "Contrat sur mesure")

	got := previewPlanAs(r, "", hidden.ID)
	unknown := previewPlanAs(r, "", uuid.New())

	assert.Equal(t, http.StatusNotFound, got.Code, "a hidden plan must not be priced for an anonymous caller")
	assert.Equal(t, unknown.Code, got.Code)
	assert.Equal(t, unknown.Body.String(), got.Body.String(),
		"a hidden plan must be indistinguishable from a missing one")
}

// The purchase dialog (ocf-front BuyPlacesDialog.vue) prices the hidden seat
// plans that /subscription-batches/purchasable-plans lists for their buyer.
func TestPricingPreview_SeatBuyerOnHiddenSeatPlan_IsPriced(t *testing.T) {
	db := freshTestDB(t)
	r := pricingPreviewRouter(t, db, nil)
	const buyer = "seat-buyer-731"
	seedTrainerWithGroupManagement(t, db, buyer)
	seat := seedSellableSeat(t, db, "Siège élève — mensuel", true)

	got := previewPlanAs(r, buyer, seat.ID)

	assert.Equal(t, http.StatusOK, got.Code, "body=%s", got.Body.String())
	assert.Contains(t, got.Body.String(), `"total_monthly_cost":2700`, "three seats at 900")
}

// Only the seat's buyer is widened: an anonymous caller gets the same 404 as
// for any hidden plan.
func TestPricingPreview_AnonymousOnHiddenSeatPlan_IsNotFound(t *testing.T) {
	db := freshTestDB(t)
	r := pricingPreviewRouter(t, db, nil)
	seat := seedSellableSeat(t, db, "Siège élève — mensuel", true)

	assert.Equal(t, http.StatusNotFound, previewPlanAs(r, "", seat.ID).Code)
}

func TestPricingPreview_LearnerOnHiddenSeatPlan_IsNotFound(t *testing.T) {
	db := freshTestDB(t)
	r := pricingPreviewRouter(t, db, nil)
	seat := seedSellableSeat(t, db, "Siège élève — mensuel", true)

	assert.Equal(t, http.StatusNotFound, previewPlanAs(r, "learner-no-plan-731", seat.ID).Code,
		"a member whose plan cannot buy seats")
}

// The widening is for seat plans only: a buyer of seats is not shown a hidden
// contract plan.
func TestPricingPreview_SeatBuyerOnHiddenContractPlan_IsNotFound(t *testing.T) {
	db := freshTestDB(t)
	r := pricingPreviewRouter(t, db, nil)
	const buyer = "seat-buyer-contract-731"
	seedTrainerWithGroupManagement(t, db, buyer)
	contract := seedHiddenPlan(t, db, "Contrat sur mesure")

	assert.Equal(t, http.StatusNotFound, previewPlanAs(r, buyer, contract.ID).Code)
}

func TestPricingPreview_AnonymousOnCatalogPlan_IsPriced(t *testing.T) {
	db := freshTestDB(t)
	r := pricingPreviewRouter(t, db, nil)
	listed := seedCatalogPlan(t, db, "Solo")

	assert.Equal(t, http.StatusOK, previewPlanAs(r, "", listed.ID).Code, "the public pricing page must keep working")
}

// An administrator sees every plan through GET /subscription-plans/:id, so the
// preview answers for them too. It only can if the route identifies the caller.
func TestPricingPreview_AdminOnHiddenPlan_IsPriced(t *testing.T) {
	db := freshTestDB(t)
	const admin = "platform-admin-731"
	r := pricingPreviewRouter(t, db, map[string][]string{admin: {"administrator"}})
	hidden := seedHiddenPlan(t, db, "Contrat sur mesure")

	assert.Equal(t, http.StatusOK, previewPlanAs(r, admin, hidden.ID).Code)
}

// The route is public: a token that does not parse leaves the caller anonymous
// instead of refusing the request.
func TestPricingPreview_UnparsableToken_StillPricesCatalogPlan(t *testing.T) {
	db := freshTestDB(t)
	r := pricingPreviewRouter(t, db, nil)
	casdoor.JwtTokenParser = func(string) (*casdoorsdk.Claims, error) { return nil, errors.New("bad token") }
	listed := seedCatalogPlan(t, db, "Solo")

	assert.Equal(t, http.StatusOK, previewPlanAs(r, "garbage-token", listed.ID).Code)
}
