package payment_tests

// #461: a team organization with no subscription lets its staff use the plan they
// hold themselves. That is the trainer case and it must keep working — he creates
// an org to hold his classes and his Formateur plan applies inside it.
//
// The fallback used to resolve the user's globally highest-priority plan, which
// includes plans inherited through membership of OTHER organizations. So a member
// of a school could create their own team org — they are its owner, so every role
// check passes — and run classes and terminals inside it on the school's plan, in
// a workspace the school cannot see or administer.
//
// The distinction these tests pin: a plan you HOLD follows you, a plan you merely
// BENEFIT FROM elsewhere does not.

import (
	"testing"
	"time"

	entityManagementModels "soli/formations/src/entityManagement/models"
	groupModels "soli/formations/src/groups/models"
	organizationModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/models"
	"soli/formations/src/payment/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedPlanFor creates a plan at the given priority.
func seedPlanFor(t *testing.T, db *gorm.DB, name string, priority int) *models.SubscriptionPlan {
	return seedPlan(t, db, models.SubscriptionPlan{Name: name, Priority: priority, GroupManagementEnabled: true, MaxCPU: 8000, MaxMemoryMB: 8192})
}

// seedOrgOwning creates a team org owned by ownerID, optionally holding a plan,
// and enrols extraMembers as plain members.
func seedOrgOwning(
	t *testing.T,
	db *gorm.DB,
	name string,
	ownerID string,
	plan *models.SubscriptionPlan,
	extraMembers ...string,
) uuid.UUID {
	t.Helper()

	org := &organizationModels.Organization{
		BaseModel:        entityManagementModels.BaseModel{ID: uuid.New()},
		Name:             name,
		DisplayName:      name,
		OwnerUserID:      ownerID,
		OrganizationType: organizationModels.OrgTypeTeam,
		IsActive:         true,
	}
	require.NoError(t, db.Omit("Metadata").Create(org).Error)

	members := append([]string{ownerID}, extraMembers...)
	for i, uid := range members {
		role := organizationModels.OrgRoleMember
		if i == 0 {
			role = organizationModels.OrgRoleOwner
		}
		require.NoError(t, db.Omit("Metadata").Create(&organizationModels.OrganizationMember{
			BaseModel:      entityManagementModels.BaseModel{ID: uuid.New()},
			OrganizationID: org.ID,
			UserID:         uid,
			Role:           role,
			JoinedAt:       time.Now(),
			IsActive:       true,
		}).Error)
	}

	if plan != nil {
		require.NoError(t, db.Create(&models.OrganizationSubscription{
			BaseModel:          entityManagementModels.BaseModel{ID: uuid.New()},
			OrganizationID:     org.ID,
			SubscriptionPlanID: plan.ID,
			StripeCustomerID:   "cus_" + name,
			Status:             "active",
			CurrentPeriodStart: time.Now().Add(-time.Hour),
			CurrentPeriodEnd:   time.Now().AddDate(1, 0, 0),
		}).Error)
	}

	return org.ID
}

func seedPersonalSubscription(t *testing.T, db *gorm.DB, userID string, plan *models.SubscriptionPlan, subType string) {
	t.Helper()
	require.NoError(t, db.Create(&models.UserSubscription{
		BaseModel:          entityManagementModels.BaseModel{ID: uuid.New()},
		UserID:             userID,
		SubscriptionPlanID: plan.ID,
		SubscriptionType:   subType,
		Status:             "active",
		CurrentPeriodStart: time.Now().Add(-time.Hour),
		CurrentPeriodEnd:   time.Now().AddDate(0, 1, 0),
	}).Error)
}

// The leak. A student belongs to a school on a high-priority plan and holds
// nothing of their own. They create their own team org, which owns no
// subscription — and must NOT inherit the school's plan into it.
func TestResolveForOrg_DoesNotCarryAnotherOrgsPlanIntoAnOrgYouCreate(t *testing.T) {
	db := freshTestDB(t)

	const student = "student-karim"

	schoolPlan := seedPlanFor(t, db, "Ecole / OF", 30)
	seedOrgOwning(t, db, "esitech", "school-admin", schoolPlan, student)

	// The student's own organization: they own it, it holds no plan.
	ownOrgID := seedOrgOwning(t, db, "karim-private", student, nil)

	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(student, &ownOrgID)

	require.NoError(t, err)
	assert.Equal(t, free.ID, result.Plan.ID,
		"a member of a school must not re-host the school's plan in an organization "+
			"they create for themselves — the school cannot see or administer it")
	assert.Equal(t, services.PlanSourceFree, result.Source)
}

// The trainer case, which must keep working: his own plan follows him into the
// organization he created to hold his classes.
func TestResolveForOrg_CarriesYourOwnPlanIntoYourOwnOrg(t *testing.T) {
	db := freshTestDB(t)

	const trainer = "trainer-marc"

	formateur := seedPlanFor(t, db, "Formateur", 20)
	seedPersonalSubscription(t, db, trainer, formateur, "personal")

	orgID := seedOrgOwning(t, db, "marc-formations", trainer, nil)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(trainer, &orgID)

	require.NoError(t, err)
	require.NotNil(t, result.Plan)
	assert.Equal(t, formateur.ID, result.Plan.ID, "a personally-bought plan follows its owner")
	assert.Equal(t, services.PlanSourceOwnPlan, result.Source)
	assert.True(t, result.IsFallback, "the org owns nothing, so this is the owner's own plan")
}

// seedSeat assigns userID a seat from a batch purchaserID bought, optionally
// linked to a class.
func seedSeat(t *testing.T, db *gorm.DB, userID, purchaserID string, plan *models.SubscriptionPlan, classID *uuid.UUID) {
	t.Helper()
	batch := &models.SubscriptionBatch{
		BaseModel:            entityManagementModels.BaseModel{ID: uuid.New()},
		PurchaserUserID:      purchaserID,
		SubscriptionPlanID:   plan.ID,
		GroupID:              classID,
		StripeSubscriptionID: "sub_" + uuid.NewString(),
		TotalQuantity:        1,
		AssignedQuantity:     1,
		Status:               "active",
		CurrentPeriodStart:   time.Now().Add(-time.Hour),
		CurrentPeriodEnd:     time.Now().AddDate(0, 1, 0),
	}
	require.NoError(t, db.Create(batch).Error)
	require.NoError(t, db.Create(&models.UserSubscription{
		BaseModel:           entityManagementModels.BaseModel{ID: uuid.New()},
		UserID:              userID,
		SubscriptionPlanID:  plan.ID,
		SubscriptionBatchID: &batch.ID,
		SubscriptionType:    "assigned",
		Status:              "active",
		CurrentPeriodStart:  time.Now().Add(-time.Hour),
		CurrentPeriodEnd:    time.Now().AddDate(0, 1, 0),
	}).Error)
}

// seedClassIn creates a class of the organization.
func seedClassIn(t *testing.T, db *gorm.DB, orgID uuid.UUID, ownerID string) uuid.UUID {
	t.Helper()
	class := &groupModels.ClassGroup{
		BaseModel:      entityManagementModels.BaseModel{ID: uuid.New()},
		Name:           "class-" + uuid.NewString()[:8],
		DisplayName:    "Class",
		OwnerUserID:    ownerID,
		OrganizationID: &orgID,
	}
	require.NoError(t, db.Omit("Metadata").Create(class).Error)
	return class.ID
}

// A trainer pays for his learners through seats: a seat from a batch the owner
// bought applies in his organization.
func TestResolveForOrg_SeatBoughtByTheOwner_AppliesInHisOrg(t *testing.T) {
	db := freshTestDB(t)
	const learner = "learner-with-seat"
	seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	seatPlan := seedPlanFor(t, db, "Learner Seat", 10)
	orgID := seedOrgOwning(t, db, "marc-formations", "trainer-marc", nil, learner)
	seedSeat(t, db, learner, "trainer-marc", seatPlan, nil)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(learner, &orgID)

	require.NoError(t, err)
	assert.Equal(t, seatPlan.ID, result.Plan.ID)
	assert.Equal(t, services.PlanSourceSeat, result.Source)
	assert.NotNil(t, result.UserSubscription)
}

// A seat linked to one of the organization's classes applies there, whoever bought it.
func TestResolveForOrg_SeatLinkedToAClassOfTheOrg_Applies(t *testing.T) {
	db := freshTestDB(t)
	const learner = "learner-class-seat"
	seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	seatPlan := seedPlanFor(t, db, "Learner Seat", 10)
	orgID := seedOrgOwning(t, db, "of-formations", "of-owner", nil, learner)
	classID := seedClassIn(t, db, orgID, "of-teacher")
	seedSeat(t, db, learner, "of-teacher", seatPlan, &classID)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(learner, &orgID)

	require.NoError(t, err)
	assert.Equal(t, services.PlanSourceSeat, result.Source)
}

// A seat this organization does not pay for stays out: one a manager bought for
// no class, one from another organization's owner, or one its own owner bought
// for another organization's class.
func TestResolveForOrg_SeatTheOrgDoesNotPayFor_GivesTheFreePlan(t *testing.T) {
	db := freshTestDB(t)
	const learner = "learner-foreign-seat"
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	seatPlan := seedPlanFor(t, db, "Learner Seat", 10)
	orgID := seedOrgOwning(t, db, "of-formations", "of-owner", nil, learner)
	seedSeat(t, db, learner, "some-manager", seatPlan, nil)
	otherOrgID := seedOrgOwning(t, db, "other-school", "other-owner", nil)
	otherClass := seedClassIn(t, db, otherOrgID, "other-owner")
	seedSeat(t, db, learner, "other-owner", seatPlan, &otherClass)
	// Bought by this org's owner, but for another organization's class: the
	// batch belongs to that class's organization.
	seedSeat(t, db, learner, "of-owner", seatPlan, &otherClass)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(learner, &orgID)

	require.NoError(t, err)
	assert.Equal(t, free.ID, result.Plan.ID)
	assert.Equal(t, services.PlanSourceFree, result.Source)
}

// The school itself is unaffected: acting INSIDE the school, its plan applies and
// the budget is the school's shared pool.
func TestResolveForOrg_SchoolMembersStillInheritTheSchoolsPlanInsideIt(t *testing.T) {
	db := freshTestDB(t)

	const student = "student-karim"

	schoolPlan := seedPlanFor(t, db, "Ecole / OF", 30)
	schoolID := seedOrgOwning(t, db, "esitech", "school-admin", schoolPlan, student)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(student, &schoolID)

	require.NoError(t, err)
	require.NotNil(t, result.Plan)
	assert.Equal(t, schoolPlan.ID, result.Plan.ID,
		"inside the school the school's plan applies; it caps this member alone, not the school as a pool")
}

// Of two seats the organization pays for, the higher plan applies, as for the
// plan a user holds: the newer seat does not win by being newer.
func TestResolveForOrg_TwoSeatsInTheOrg_TheHigherPlanApplies(t *testing.T) {
	db := freshTestDB(t)
	const learner = "learner-two-seats"
	seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	high := seedPlanFor(t, db, "Seat XL", 20)
	low := seedPlanFor(t, db, "Seat S", 10)
	orgID := seedOrgOwning(t, db, "marc-formations", "trainer-marc", nil, learner)
	seedSeat(t, db, learner, "trainer-marc", high, nil)
	seedSeat(t, db, learner, "trainer-marc", low, nil)
	require.NoError(t, db.Model(&models.UserSubscription{}).
		Where("user_id = ? AND subscription_plan_id = ?", learner, low.ID).
		Update("created_at", time.Now().Add(time.Hour)).Error)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(learner, &orgID)

	require.NoError(t, err)
	assert.Equal(t, high.ID, result.Plan.ID)
}

// A seat counts only where its batch belongs: a teacher of an organization
// without a plan does not carry in a classroom seat another organization pays
// for (#461).
func TestResolveForOrg_TeacherHoldingAnotherOrgsClassroomSeat_GetsTheFreePlan(t *testing.T) {
	db := freshTestDB(t)
	const teacher = "teacher-with-foreign-seat"
	free := seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	classroomSeat := seedPlanFor(t, db, "Seat with classes", 30)
	seedOrgOwning(t, db, "school-a", "school-a-owner", nil)
	seedSeat(t, db, teacher, "school-a-owner", classroomSeat, nil)
	orgID := seedOrgOwning(t, db, "teacher-own-org", "teacher-org-owner", nil)
	addOrgMemberWithRole(t, db, orgID, teacher, "teacher")

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(teacher, &orgID)

	require.NoError(t, err)
	assert.Equal(t, free.ID, result.Plan.ID)
	assert.Equal(t, services.PlanSourceFree, result.Source)
}

// "Staff here" is one definition: teacher or above in the organization, or
// manager of one of its classes. A class co-manager whose org role is member
// uses the Formateur he holds, and writes labs.
func TestResolveForOrg_ClassCoManagerHoldingFormateur_UsesHisOwnPlan(t *testing.T) {
	db := freshTestDB(t)
	const coManager = "class-co-manager"
	seedPlan(t, db, models.SubscriptionPlan{Name: "Free", IsDefaultFree: true})
	formateur := seedPlan(t, db, models.SubscriptionPlan{Name: "Formateur", Priority: 40,
		GroupManagementEnabled: true, LabAuthoringEnabled: true, MaxCPU: 8000, MaxMemoryMB: 8192})
	seedPersonalSubscription(t, db, coManager, formateur, "personal")
	orgID := seedOrgOwning(t, db, "trainer-org", "trainer-owner", nil, coManager)
	classID := seedClassIn(t, db, orgID, "trainer-owner")
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
		GroupID: classID, UserID: coManager, Role: groupModels.GroupMemberRoleManager,
		JoinedAt: time.Now(), IsActive: true,
	}).Error)

	result, err := services.NewEffectivePlanService(db).GetUserEffectivePlan(coManager, &orgID)

	require.NoError(t, err)
	assert.Equal(t, services.PlanSourceOwnPlan, result.Source)
	assert.True(t, services.CanAuthorLabs(db, coManager, []string{"member"}, &orgID))
}
