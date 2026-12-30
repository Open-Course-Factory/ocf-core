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
	paying := seedPlan(t, db, models.SubscriptionPlan{Name: "Formateur", PriceAmount: 1990, Priority: 40, LabAuthoringEnabled: true, GroupManagementEnabled: true})
	// The owner's own plan stands in for his organization's only when it runs
	// classes, as Formateur and school contracts do.
	contract := seedPlan(t, db, models.SubscriptionPlan{Name: "Contrat — école", PriceAmount: 0, Priority: 50, LabAuthoringEnabled: true, GroupManagementEnabled: true})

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

// featureVerdict reads one boolean verdict of GET /users/me/features, which
// must always be present.
func featureVerdict(t *testing.T, w *httptest.ResponseRecorder, field string) bool {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	verdict, present := resp[field].(bool)
	require.True(t, present, "%s is part of the contract: %s", field, w.Body.String())
	return verdict
}

// GET /users/me/features says whether the user may write labs, as the write
// routes decide it: the role that writes labs in the organization asked
// about AND a plan there that includes it (can_author_labs), and whether that
// holds in at least one of their organizations (authors_labs_somewhere). A
// student owns a personal organization on the free plan and learns in a
// paying school: neither half alone may open the editor.
func TestUsersMeFeatures_SaysWhereTheUserWritesLabs(t *testing.T) {
	db := freshTestDB(t)
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Découverte", IsDefaultFree: true})
	school := seedPlan(t, db, models.SubscriptionPlan{Name: "Contrat — école", Priority: 50, LabAuthoringEnabled: true})
	const teacher, student = "school-teacher", "school-student"
	schoolOrg, _ := createOrgWithSubscription(t, db, "school", "school-owner", school)
	addOrgMemberWithRole(t, db, schoolOrg.ID, teacher, "teacher")
	addOrgMemberWithRole(t, db, schoolOrg.ID, student, "member")
	for _, user := range []string{teacher, student} {
		createUserSubscription(t, db, user, free)
	}
	studentOwn := createPersonalOrgWithoutSubscription(t, db, "personal-"+student, student)

	assert.True(t, featureVerdict(t, getFeaturesInOrg(t, db, teacher, schoolOrg.ID), "can_author_labs"), "a teacher of a paying school")
	assert.False(t, featureVerdict(t, getFeaturesInOrg(t, db, student, schoolOrg.ID), "can_author_labs"), "a student of the school: the role refuses")
	assert.False(t, featureVerdict(t, getFeaturesInOrg(t, db, student, studentOwn.ID), "can_author_labs"), "the student's own organization: the plan refuses")

	for _, w := range []*httptest.ResponseRecorder{getFeatures(t, db, teacher, ""), getFeaturesInOrg(t, db, teacher, schoolOrg.ID)} {
		assert.True(t, featureVerdict(t, w, "authors_labs_somewhere"), "the teacher writes labs in the school")
	}
	for _, w := range []*httptest.ResponseRecorder{getFeatures(t, db, student, ""), getFeaturesInOrg(t, db, student, studentOwn.ID)} {
		assert.False(t, featureVerdict(t, w, "authors_labs_somewhere"), "the student writes labs nowhere")
	}
}

// The features list carries a hint for menus ("available in organization X");
// the right itself is can_author_labs.
func TestDerivePlanEntitlements_ProjectsLabAuthoring(t *testing.T) {
	assert.Contains(t, services.DerivePlanEntitlements(&models.SubscriptionPlan{LabAuthoringEnabled: true}), "lab_authoring")
	assert.NotContains(t, services.DerivePlanEntitlements(&models.SubscriptionPlan{}), "lab_authoring")
}
