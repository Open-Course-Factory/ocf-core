package payment_tests

// Writing labs is for the plans that include it (#710): the free plan runs labs
// and writes none. Contract plans cost nothing on the platform and include it,
// so the rule is the plan flag, never the price.

import (
	"encoding/json"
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

func TestCanAuthorLabs_FollowsThePlanThatAppliesInTheOrganization(t *testing.T) {
	db := freshTestDB(t)
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Découverte", IsDefaultFree: true})
	paying := seedPlan(t, db, models.SubscriptionPlan{Name: "Formateur", PriceAmount: 1990, Priority: 40, LabAuthoringEnabled: true})
	contract := seedPlan(t, db, models.SubscriptionPlan{Name: "Contrat — école", PriceAmount: 0, Priority: 50, LabAuthoringEnabled: true})

	cases := []struct {
		user string
		plan *models.SubscriptionPlan
		want bool
	}{
		{"free-user", free, false},
		{"paying-user", paying, true},
		{"contract-user", contract, true},
		{"no-plan-user", nil, false},
	}
	for _, c := range cases {
		if c.plan != nil {
			createUserSubscription(t, db, c.user, c.plan)
		}
		org := createTeamOrgWithoutSubscription(t, db, "org-of-"+c.user, c.user)
		assert.Equal(t, c.want, services.CanAuthorLabs(db, c.user, []string{"member"}, &org.ID), c.user)
	}
}

func TestCanAuthorLabs_AdministratorsPass(t *testing.T) {
	db := freshTestDB(t)
	org := createTeamOrgWithoutSubscription(t, db, "admin-org", "platform-admin")

	assert.True(t, services.CanAuthorLabs(db, "platform-admin", []string{"administrator"}, &org.ID))
}

func TestSubscriptionPlanConverter_DtoToModel_PreservesLabAuthoringEnabled(t *testing.T) {
	out, err := getSubscriptionPlanOps(t).ConvertDtoToModel(dto.CreateSubscriptionPlanInput{
		Name: "Lab authors", PriceAmount: 1000, Currency: "eur", BillingInterval: "month", LabAuthoringEnabled: true,
	})
	require.NoError(t, err)
	model, ok := out.(*models.SubscriptionPlan)
	require.True(t, ok, "converter must return *SubscriptionPlan, got %T", out)

	assert.True(t, model.LabAuthoringEnabled)
}

// The plan form switches the flag on and off; a PATCH that does not name it
// (the bootstrap script, an older front) leaves it as it was.
func TestSubscriptionPlan_LabAuthoringPatchedEndToEnd(t *testing.T) {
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
		return reloaded.LabAuthoringEnabled
	}

	assert.True(t, patch(`{"lab_authoring_enabled":true}`))
	assert.True(t, patch(`{"description":"Renamed offer"}`), "a PATCH without the flag keeps it")
	assert.False(t, patch(`{"lab_authoring_enabled":false}`))
}

// A fresh environment seeds the plans the startup backfill leaves in
// production: every paid plan but the learner seats writes labs, the free one
// does not.
func TestCatalogue_EveryPaidPlanButSeatsWritesLabsAndTheFreeOneDoesNot(t *testing.T) {
	paid, err := services.PaidCatalogue()
	require.NoError(t, err)
	require.NotEmpty(t, paid)
	for _, plan := range paid {
		assert.Equal(t, !plan.BulkPurchasable, plan.LabAuthoringEnabled, plan.Name)
	}
	free, err := services.FreePlanTemplate()
	require.NoError(t, err)
	assert.False(t, free.LabAuthoringEnabled)
}

// GET /users/me/features carries CanAuthorLabs so the front opens the lab
// editor exactly when the write routes would accept the user: in the
// organization asked about, or across all of them without one.
func TestUsersMeFeatures_SaysWhetherThePlanWritesLabs(t *testing.T) {
	canAuthorLabs := func(w *httptest.ResponseRecorder) bool {
		t.Helper()
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp struct {
			CanAuthorLabs *bool `json:"can_author_labs"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.NotNil(t, resp.CanAuthorLabs, "can_author_labs is part of the contract")
		return *resp.CanAuthorLabs
	}
	for _, writesLabs := range []bool{false, true} {
		db := freshTestDB(t)
		const userID = "features-author"
		plan := seedPlan(t, db, models.SubscriptionPlan{Name: "Plan", Priority: 20, LabAuthoringEnabled: writesLabs})
		createUserSubscription(t, db, userID, plan)
		org := createTeamOrgWithoutSubscription(t, db, "features-org", userID)

		assert.Equal(t, writesLabs, canAuthorLabs(getFeaturesInOrg(t, db, userID, org.ID)), "in the organization")
		assert.Equal(t, writesLabs, canAuthorLabs(getFeatures(t, db, userID, "")), "without one")
	}
}

// The features list carries a hint for menus ("available in organization X");
// the right itself is can_author_labs.
func TestDerivePlanEntitlements_ProjectsLabAuthoring(t *testing.T) {
	assert.Contains(t, services.DerivePlanEntitlements(&models.SubscriptionPlan{LabAuthoringEnabled: true}), "lab_authoring")
	assert.NotContains(t, services.DerivePlanEntitlements(&models.SubscriptionPlan{}), "lab_authoring")
}
