package payment_tests

import (
	"testing"
	"time"

	organizationModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/models"
	"soli/formations/src/payment/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The team-organization resolution is a ladder: role plan (only beside a live
// org subscription) > org subscription > the member's own plan (teacher+ and
// with classes) > a seat the org pays for > the free plan. One test per rung.

func TestEffectivePlan_TeamOrgOwnerHoldingClassroomPlan_UsesOwnPlanAndRunsClasses(t *testing.T) {
	db := freshTestDB(t)
	ownerID := "owner-own-formateur"
	seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	formateur := seedPlanFor(t, db, "Formateur", 40)
	createUserSubscription(t, db, ownerID, formateur)
	org := createTeamOrgWithoutSubscription(t, db, "trainer-org", ownerID)

	svc := services.NewEffectivePlanService(db)
	result, err := svc.GetUserEffectivePlan(ownerID, &org.ID)

	require.NoError(t, err)
	assert.Equal(t, formateur.ID, result.Plan.ID)
	assert.Equal(t, services.PlanSourceOwnPlan, result.Source)
	assert.Equal(t, org.Name, result.OrganizationName)
	assert.True(t, svc.CanRunClassrooms(ownerID, &org.ID).Allowed, "the owner creates classes on his own Formateur")
}

func TestEffectivePlan_TeacherHoldingClassroomPlan_UsesOwnPlanAndRunsClasses(t *testing.T) {
	db := freshTestDB(t)
	seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	formateur := seedPlanFor(t, db, "Formateur", 40)
	org := createTeamOrgWithoutSubscription(t, db, "training-org", "of-owner")
	addOrgMemberWithRole(t, db, org.ID, "of-teacher", "teacher")
	createUserSubscription(t, db, "of-teacher", formateur)

	svc := services.NewEffectivePlanService(db)
	result, err := svc.GetUserEffectivePlan("of-teacher", &org.ID)

	require.NoError(t, err)
	assert.Equal(t, services.PlanSourceOwnPlan, result.Source)
	assert.True(t, svc.CanRunClassrooms("of-teacher", &org.ID).Allowed)
}

// The organization decides for its learners: a plan a plain member holds
// applies in their personal organization, not here, Formateur included.
func TestEffectivePlan_PlainMemberHoldingTheirOwnPlan_GetsTheFreePlan(t *testing.T) {
	for _, held := range []struct {
		name       string
		classrooms bool
	}{{"Solo", false}, {"Formateur", true}} {
		t.Run(held.name, func(t *testing.T) {
			db := freshTestDB(t)
			free := seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
			plan := createPlan(t, db, held.name, 20, 0)
			require.NoError(t, db.Model(plan).Update("group_management_enabled", held.classrooms).Error)
			org := createTeamOrgWithoutSubscription(t, db, "trainer-org", "trainer")
			addOrgMemberWithRole(t, db, org.ID, "learner", "member")
			createUserSubscription(t, db, "learner", plan)

			result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan("learner", &org.ID)

			require.NoError(t, err)
			assert.Equal(t, free.ID, result.Plan.ID)
			assert.Equal(t, services.PlanSourceFree, result.Source)
			assert.True(t, result.IsFallback)
			assert.Nil(t, result.UserSubscription, "the free plan is no subscription row")
		})
	}
}

// Labinux's assignment decides: the owner resolves to the org subscription
// even when the plan he holds ranks higher.
func TestEffectivePlan_OrgSubscription_WinsOverTheOwnersHigherOwnPlan(t *testing.T) {
	db := freshTestDB(t)
	formateur := seedPlanFor(t, db, "Formateur", 40)
	assigned := createPlan(t, db, "Assigned", 10, 0)
	createUserSubscription(t, db, "owner", formateur)
	org, _ := createOrgWithSubscriptionAndType(t, db, "assigned-org", "owner", assigned, organizationModels.OrgTypeTeam)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan("owner", &org.ID)

	require.NoError(t, err)
	assert.Equal(t, assigned.ID, result.Plan.ID)
	assert.Equal(t, services.PlanSourceOrganization, result.Source)
}

// A role plan maps seats of a contract: once the contract lapses, the mapping
// grants nothing and the member goes down the ladder.
func TestEffectivePlan_RolePlan_SkippedWhenTheOrgSubscriptionLapsed(t *testing.T) {
	db := freshTestDB(t)
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	contract := createPlan(t, db, "Contract", 30, 0)
	seat := createPlan(t, db, "Seat XL", 15, 0)
	org, orgSub := createOrgWithSubscriptionAndType(t, db, "school", "school-owner", contract, organizationModels.OrgTypeTeam)
	addOrgMemberWithRole(t, db, org.ID, "student", "member")
	createOrgRolePlan(t, db, org.ID, "member", seat)
	require.NoError(t, db.Model(orgSub).Update("status", "cancelled").Error)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan("student", &org.ID)

	require.NoError(t, err)
	assert.Equal(t, free.ID, result.Plan.ID)
	assert.Equal(t, services.PlanSourceFree, result.Source)
}

func TestEffectivePlanService_TeamOrgWithSubscription_NoFallback(t *testing.T) {
	db := freshTestDB(t)
	userID := "user-no-fallback"

	personalPlan := createPlan(t, db, "PersonalBasic", 5, 2)
	createUserSubscription(t, db, userID, personalPlan)

	teamPlan := createPlan(t, db, "TeamEnterprise", 20, 10)
	teamOrg, _ := createOrgWithSubscriptionAndType(t, db, "team-with-sub", userID, teamPlan, organizationModels.OrgTypeTeam)

	svc := services.NewEffectivePlanService(db)
	result, err := svc.GetUserEffectivePlan(userID, &teamOrg.ID)

	assert.NoError(t, err)
	assert.NotNil(t, result)

	assert.Equal(t, teamPlan.ID, result.Plan.ID)
	assert.Equal(t, services.PlanSourceOrganization, result.Source)
	assert.Nil(t, result.UserSubscription)
	assert.NotNil(t, result.OrganizationSubscription)

	assert.False(t, result.IsFallback, "IsFallback should be false when org has its own subscription")
}

func TestEffectivePlanService_PersonalOrg_NoFallback(t *testing.T) {
	db := freshTestDB(t)
	userID := "user-personal-org-no-fallback"

	personalPlan := createPlan(t, db, "PersonalStarter", 5, 3)
	createUserSubscription(t, db, userID, personalPlan)

	personalOrg := createPersonalOrgWithoutSubscription(t, db, "my-personal-org", userID)

	svc := services.NewEffectivePlanService(db)
	result, err := svc.GetUserEffectivePlan(userID, &personalOrg.ID)

	assert.NoError(t, err)
	assert.NotNil(t, result)

	assert.Equal(t, personalPlan.ID, result.Plan.ID)
	assert.Equal(t, services.PlanSourcePersonal, result.Source)
	assert.NotNil(t, result.UserSubscription)
	assert.Nil(t, result.OrganizationSubscription)

	assert.False(t, result.IsFallback, "IsFallback should be false for personal org context")
}

// A Formateur who assigns himself a seat still holds Formateur: the newest row
// is the seat, but the plan he holds is the highest one (frustration 6).
func TestCanPurchaseSeats_FormateurWhoAlsoHoldsANewerSeat_StillAllowed(t *testing.T) {
	db := freshTestDB(t)
	formateur := seedPlanFor(t, db, "Formateur", 40)
	seat := createPlan(t, db, "Seat", 15, 0)
	createUserSubscription(t, db, "trainer", formateur)
	seatSub := createUserSubscription(t, db, "trainer", seat)
	require.NoError(t, db.Model(seatSub).Updates(map[string]any{
		"subscription_type": "assigned", "created_at": seatSub.CreatedAt.Add(time.Hour)}).Error)

	verdict := services.NewEffectivePlanService(db).CanPurchaseSeats("trainer")

	assert.True(t, verdict.Allowed, verdict.Reason)
	assert.Equal(t, formateur.ID, verdict.Plan.ID)
}
