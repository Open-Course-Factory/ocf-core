// tests/payment/currentSubscriptionRolePlan_test.go
//
// A plan that reaches a user through an organization ROLE mapping comes with
// Source=role_plan and no organization subscription row: the mapping is
// not a subscription. /user-subscriptions/current dereferenced that nil and
// crashed for every student of an organization the moment its member role was
// mapped to a seat plan (2026-09-06, soli-orsys).
package payment_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"soli/formations/src/payment/models"
	paymentRoutes "soli/formations/src/payment/routes"
	"soli/formations/src/payment/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEffectivePlan_RoleMappingResolvesWithoutASubscriptionRow(t *testing.T) {
	db := freshTestDB(t)
	orgPlan := planWithBudget(t, db, "Formateur classe", 40, 24000, 12288)
	seatPlan := planWithBudget(t, db, "Siege eleve XL", 10, 4000, 4096)
	org := orgSubscriptionOn(t, db, "teacher-1", orgPlan)
	addMemberWithRole(t, db, org.ID, "learner-1", "member")
	rolePlanOn(t, db, org.ID, "member", seatPlan.ID)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan("learner-1", &org.ID)

	require.NoError(t, err)
	assert.Equal(t, services.PlanSourceRolePlan, result.Source)
	assert.Equal(t, seatPlan.ID, result.Plan.ID)
	assert.Nil(t, result.OrganizationSubscription, "a role mapping carries no subscription row: callers must not dereference it")
}

func TestOrganizationPlanToUserDTO_PresentsARoleMappedPlanWithoutASubscription(t *testing.T) {
	db := freshTestDB(t)
	seatPlan := planWithBudget(t, db, "Siege eleve XL", 10, 4000, 4096)

	out := paymentRoutes.OrganizationPlanToUserDTO("learner-1", nil, seatPlan)

	assert.Equal(t, "learner-1", out.UserID)
	assert.Equal(t, seatPlan.ID, out.SubscriptionPlanID)
	assert.Equal(t, "Siege eleve XL", out.SubscriptionPlan.Name)
	assert.Equal(t, "active", out.Status)
	assert.Equal(t, "organization", out.SubscriptionType)
	assert.True(t, out.IsPrimary)
	assert.Equal(t, uuid.Nil, out.ID, "no subscription row, no id to report")
}

func TestOrganizationPlanToUserDTO_KeepsTheSubscriptionFieldsWhenThereIsOne(t *testing.T) {
	db := freshTestDB(t)
	orgPlan := planWithBudget(t, db, "Formateur classe", 40, 24000, 12288)
	org := orgSubscriptionOn(t, db, "teacher-1", orgPlan)
	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan("teacher-1", &org.ID)
	require.NoError(t, err)
	require.NotNil(t, result.OrganizationSubscription)

	out := paymentRoutes.OrganizationPlanToUserDTO("teacher-1", result.OrganizationSubscription, result.Plan)

	assert.Equal(t, result.OrganizationSubscription.ID, out.ID)
	assert.Equal(t, result.OrganizationSubscription.Status, out.Status)
	assert.Equal(t, "Formateur classe", out.SubscriptionPlan.Name)
}

// getCurrentSubscription calls GET /user-subscriptions/current as userID in orgID.
func getCurrentSubscription(t *testing.T, db *gorm.DB, userID string, orgID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", userID); c.Next() })
	router.GET("/current", paymentRoutes.NewSubscriptionController(db).GetUserSubscription)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/current?organization_id="+orgID.String(), nil))
	return w
}

// Every rung of the team-organization ladder answers, and says which it is:
// a learner on the free plan is no subscription row, and must not be a 500.
func TestCurrentSubscription_EachRungAnswersWithItsSource(t *testing.T) {
	db := freshTestDB(t)
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	formateur := seedPlanFor(t, db, "Formateur", 40)
	seatPlan := createPlan(t, db, "Seat", 15, 0)
	createUserSubscription(t, db, "owner", formateur)
	org := createTeamOrgWithoutSubscription(t, db, "trainer-org", "owner")
	addOrgMemberWithRole(t, db, org.ID, "learner", "member")
	addOrgMemberWithRole(t, db, org.ID, "seated", "member")
	seedSeat(t, db, "seated", "owner", seatPlan, nil)

	for user, want := range map[string]struct {
		source string
		plan   uuid.UUID
	}{
		"owner":   {"own_plan", formateur.ID},
		"seated":  {"seat", seatPlan.ID},
		"learner": {"free", free.ID},
	} {
		w := getCurrentSubscription(t, db, user, org.ID)

		require.Equal(t, http.StatusOK, w.Code, "%s: %s", user, w.Body.String())
		var out struct {
			PlanSource         string    `json:"plan_source"`
			SubscriptionPlanID uuid.UUID `json:"subscription_plan_id"`
			IsFallback         bool      `json:"is_fallback"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		assert.Equal(t, want.source, out.PlanSource, user)
		assert.Equal(t, want.plan, out.SubscriptionPlanID, user)
		assert.True(t, out.IsFallback, user)
	}
}
