// tests/payment/planHealth_test.go
//
// Plan health: what a subscription plan promises, measured against what it can
// actually deliver.
//
// Mirrors scenarios/services/scenarioHealth.go. Every check asks a question the
// platform already answers at the moment it matters — the budget engine, the
// plan resolver, the Stripe checkout — and asks it early enough for an operator
// to fix the answer. A plan with nothing wrong produces no entry: the report is
// a list of things to fix, not an inventory.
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

func findingCodes(h services.PlanHealth) []string {
	out := []string{}
	for _, f := range h.Findings {
		out = append(out, f.Code)
	}
	return out
}

// A plan that can deliver what it promises produces no entry at all.
func TestPlanHealth_HealthyPlanIsAbsent(t *testing.T) {
	db := freshTestDB(t)
	// 24000 mCPU / 12288 MB affords 24 size-S sessions on both axes.
	budgetPlan(t, db, "Balanced", 24000, 12288, nil)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	assert.Empty(t, report, "a plan with nothing wrong must not appear in the report")
}

// The fault the validation hook now prevents, for rows that predate it.
func TestPlanHealth_ZeroBudgetIsBlocking(t *testing.T) {
	db := freshTestDB(t)
	budgetPlan(t, db, "No CPU", 0, 6144, nil)
	budgetPlan(t, db, "No RAM", 6000, 0, nil)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	require.Len(t, report, 2)
	for _, h := range report {
		assert.Contains(t, findingCodes(h), services.PlanHealthZeroBudget)
		for _, f := range h.Findings {
			if f.Code == services.PlanHealthZeroBudget {
				assert.Equal(t, services.PlanHealthBlocking, f.Severity)
				assert.NotEmpty(t, f.Detail, "the detail must name the axis at fault")
			}
		}
	}
}

// The front writes the sentence in the reader's language, so the axis at fault
// travels as data, not only inside the English detail.
func TestPlanHealth_ZeroBudgetNamesTheMissingAxes(t *testing.T) {
	db := freshTestDB(t)
	budgetPlan(t, db, "No CPU", 0, 6144, nil)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	require.Len(t, report, 1)
	require.Equal(t, services.PlanHealthZeroBudget, report[0].Findings[0].Code)
	assert.Equal(t, []string{"max_cpu"}, report[0].Findings[0].MissingAxes)
}

// The #481 shape: a live subscription pointing at a plan that has been deleted.
// GORM's Preload honours the soft delete and returns a zero-value plan, so the
// subscription silently entitles nothing — and used to entitle everything.
func TestPlanHealth_DanglingReferenceIsBlocking(t *testing.T) {
	db := freshTestDB(t)
	plan := budgetPlan(t, db, "Retired", 6000, 6144, nil)
	personalSubscriptionOn(t, db, "orphaned-user", plan.ID)
	require.NoError(t, db.Delete(plan).Error)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	require.Len(t, report, 1, "a deleted plan with live subscribers must be reported")
	assert.Equal(t, plan.ID.String(), report[0].PlanID)
	assert.Contains(t, findingCodes(report[0]), services.PlanHealthDanglingReference)
}

// How many still hold the deleted plan travels as data, for the front's sentence.
func TestPlanHealth_DanglingReferenceCountsHolders(t *testing.T) {
	db := freshTestDB(t)
	plan := budgetPlan(t, db, "Retired", 6000, 6144, nil)
	personalSubscriptionOn(t, db, "orphaned-user-1", plan.ID)
	personalSubscriptionOn(t, db, "orphaned-user-2", plan.ID)
	require.NoError(t, db.Delete(plan).Error)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	require.Len(t, report, 1)
	require.Equal(t, services.PlanHealthDanglingReference, report[0].Findings[0].Code)
	assert.Equal(t, 2, report[0].Findings[0].Holders)
}

// A deleted plan nobody references is simply retired, not broken.
func TestPlanHealth_DeletedPlanWithoutSubscribersIsSilent(t *testing.T) {
	db := freshTestDB(t)
	plan := budgetPlan(t, db, "Retired Cleanly", 6000, 6144, nil)
	require.NoError(t, db.Delete(plan).Error)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	assert.Empty(t, report, "a retired plan with no subscribers is not a fault")
}

// A plan offered for sale that Stripe cannot charge for.
func TestPlanHealth_CatalogPlanWithoutPriceIsWarning(t *testing.T) {
	db := freshTestDB(t)
	plan := budgetPlan(t, db, "Unsellable", 6000, 6144, nil)
	require.NoError(t, db.Model(plan).Updates(map[string]any{
		"is_catalog": true, "stripe_price_id": "", "price_amount": 1990,
	}).Error)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	require.Len(t, report, 1)
	assert.Contains(t, findingCodes(report[0]), services.PlanHealthCatalogWithoutPrice)
}

// A free catalog plan needs no Stripe price — nothing is ever charged.
func TestPlanHealth_FreeCatalogPlanNeedsNoPrice(t *testing.T) {
	db := freshTestDB(t)
	plan := budgetPlan(t, db, "Free Tier", 500, 256, nil)
	require.NoError(t, db.Model(plan).Updates(map[string]any{
		"is_catalog": true, "stripe_price_id": "",
	}).Error)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	assert.Empty(t, report, "a free plan does not need a Stripe price")
}

// The advisory that would have made 2026-09-04 visible in advance: the two
// budget axes do not afford the same number of sessions, so the plan quietly
// delivers half what its RAM suggests.
func TestPlanHealth_AxisImbalanceIsAdvisory(t *testing.T) {
	db := freshTestDB(t)
	// Formateur's real shape, measured at xs: 12 sessions by CPU, 24 by RAM.
	budgetPlan(t, db, "Formateur", 6000, 6144, nil)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	require.Len(t, report, 1)
	require.Contains(t, findingCodes(report[0]), services.PlanHealthAxisImbalance)

	for _, f := range report[0].Findings {
		if f.Code == services.PlanHealthAxisImbalance {
			assert.Equal(t, services.PlanHealthAdvisory, f.Severity,
				"an imbalance may be deliberate pricing — it is not a fault")
			assert.NotEmpty(t, f.Detail, "the detail must carry the two counts an operator needs")
		}
	}
}

// The reference size and both counts travel as data, for the front's sentence.
func TestPlanHealth_AxisImbalanceCarriesSizeAndCounts(t *testing.T) {
	db := freshTestDB(t)
	// 6000 mCPU / 6144 MB at xs (500 mCPU / 256 MB): 12 by CPU, 24 by memory.
	budgetPlan(t, db, "Formateur", 6000, 6144, nil)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	require.Len(t, report, 1)
	f := report[0].Findings[0]
	require.Equal(t, services.PlanHealthAxisImbalance, f.Code)
	assert.Equal(t, "xs", f.Size)
	assert.Equal(t, 12, f.SessionsByCPU)
	assert.Equal(t, 24, f.SessionsByMemory)
}

// A plan whose axes agree says nothing. This is the shape the MDS class plan
// was corrected to.
func TestPlanHealth_BudgetBelowSmallestSizeIsBlocking(t *testing.T) {
	db := freshTestDB(t)
	// 100 mCPU / 64 MB is under xs (500 mCPU / 256 MB).
	budgetPlan(t, db, "Too Small", 100, 64, nil)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	require.Len(t, report, 1)
	assert.Contains(t, findingCodes(report[0]), services.PlanHealthAffordsNoSize)
	assert.NotContains(t, findingCodes(report[0]), services.PlanHealthAxisImbalance,
		"a plan that affords nothing has no imbalance to describe")
	assert.NotContains(t, findingCodes(report[0]), services.PlanHealthZeroBudget,
		"its budgets are positive — this is a different fault")
}

func TestPlanHealth_ExpiredSubscriptionOnDeletedPlanIsNotDangling(t *testing.T) {
	db := freshTestDB(t)
	plan := budgetPlan(t, db, "Retired Pack", 6000, 6144, nil)
	expired := time.Now().Add(-time.Hour)
	require.NoError(t, db.Create(&models.UserSubscription{
		BaseModel:          entityManagementModels.BaseModel{ID: uuid.New()},
		UserID:             "former-holder",
		SubscriptionPlanID: plan.ID,
		SubscriptionType:   "personal",
		Status:             "active",
		ExpiresAt:          &expired,
	}).Error)
	require.NoError(t, db.Delete(plan).Error)

	report, err := services.CheckAllPlanHealth(db, newQuotaSvc(t, db))

	require.NoError(t, err)
	assert.Empty(t, report, "a subscription past its window entitles nobody, so the plan it names is retired, not dangling")
}
