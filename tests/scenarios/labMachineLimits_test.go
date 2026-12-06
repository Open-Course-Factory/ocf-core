package scenarios_test

// Pins MayHaveLabMachines, the one answer to "may this user's lab have that
// many machines": the multi_machine_labs switch (which needs machine_templates
// on too), then the cap of the plan that applies in the lab's organization.

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	configModels "soli/formations/src/configuration/models"
	paymentModels "soli/formations/src/payment/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

func switchMultiMachineLabs(t *testing.T, db *gorm.DB, on bool) {
	t.Helper()
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.MultiMachineLabsFeatureKey, Name: "x", Enabled: on}).Error)
}

// seedLabAuthorWithMachineCap makes a teacher of a team organization whose own
// plan allows labs of maxMachines machines.
func seedLabAuthorWithMachineCap(t *testing.T, db *gorm.DB, maxMachines int) (string, uuid.UUID) {
	t.Helper()
	userID := uuid.NewString() // a Casdoor id, as the audit trail records it
	orgID := createTestOrg(t, db, "someone-else")
	addOrgMember(t, db, orgID, userID, "teacher")
	plan := &paymentModels.SubscriptionPlan{Name: "plan-" + uuid.NewString()[:8], IsActive: true, MaxCPU: 1000, MaxMemoryMB: 1024,
		MaxMachinesPerLab: maxMachines, MachineTemplatesEnabled: true}
	require.NoError(t, db.Create(plan).Error)
	require.NoError(t, db.Create(&paymentModels.UserSubscription{UserID: userID, SubscriptionPlanID: plan.ID, Status: "active",
		SubscriptionType: "personal", CurrentPeriodStart: time.Now(), CurrentPeriodEnd: time.Now().AddDate(1, 0, 0)}).Error)
	return userID, orgID
}

func TestMayHaveLabMachines_PlanCapsTheCountWhileBothSwitchesAreOn(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	switchMultiMachineLabs(t, db, true)
	userID, orgID := seedLabAuthorWithMachineCap(t, db, 3)

	assert.True(t, terminalServices.MayHaveLabMachines(db, userID, []string{"member"}, &orgID, 3))
	assert.False(t, terminalServices.MayHaveLabMachines(db, userID, []string{"member"}, &orgID, 4))
}

func TestMayHaveLabMachines_EitherSwitchOff_OnlyOneMachine(t *testing.T) {
	for name, switches := range map[string][2]bool{
		"multi_machine_labs off":       {true, false},
		"machine_templates off":        {false, true},
		"no switch row (fails closed)": {false, false},
	} {
		t.Run(name, func(t *testing.T) {
			db := freshTestDB(t)
			if switches[0] || switches[1] {
				switchMachineTemplates(t, db, switches[0])
				switchMultiMachineLabs(t, db, switches[1])
			}
			userID, orgID := seedLabAuthorWithMachineCap(t, db, 8)

			assert.True(t, terminalServices.MayHaveLabMachines(db, userID, []string{"member"}, &orgID, 1), "a one-machine lab is every lab today")
			assert.False(t, terminalServices.MayHaveLabMachines(db, userID, []string{"member"}, &orgID, 2))
			assert.False(t, terminalServices.MayHaveLabMachines(db, "admin-1", []string{"administrator"}, &orgID, 2),
				"the switch applies to administrators too")
		})
	}
}

func TestMayHaveLabMachines_Administrator_NotCappedByAPlan(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	switchMultiMachineLabs(t, db, true)
	_, orgID := seedLabAuthorWithMachineCap(t, db, 1)

	assert.True(t, terminalServices.MayHaveLabMachines(db, "admin-1", []string{"administrator"}, &orgID, 12))
}

func TestMayHaveLabMachines_NoPlan_OnlyOneMachine(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	switchMultiMachineLabs(t, db, true)
	orgID := createTestOrg(t, db, "someone-else")

	assert.True(t, terminalServices.MayHaveLabMachines(db, "nobody", []string{"member"}, &orgID, 1))
	assert.False(t, terminalServices.MayHaveLabMachines(db, "nobody", []string{"member"}, &orgID, 2))
}

// seedLabAuthorWithoutTemplateRight is a teacher whose plan allows maxMachines
// machines per lab but no machine template authoring.
func seedLabAuthorWithoutTemplateRight(t *testing.T, db *gorm.DB, maxMachines int) (string, uuid.UUID) {
	t.Helper()
	userID, orgID := seedLabAuthorWithMachineCap(t, db, maxMachines)
	require.NoError(t, db.Model(&paymentModels.SubscriptionPlan{}).Where("id IN (?)",
		db.Model(&paymentModels.UserSubscription{}).Select("subscription_plan_id").Where("user_id = ?", userID)).
		Update("machine_templates_enabled", false).Error)
	return userID, orgID
}

// The cap is the plan's alone: launching a lab asks it too, and learners
// author nothing.
func TestLabMachinesCap_IsThePlansAlone(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	switchMultiMachineLabs(t, db, true)
	userID, orgID := seedLabAuthorWithoutTemplateRight(t, db, 4)

	assert.Equal(t, 4, terminalServices.LabMachinesCap(db, userID, []string{"member"}, &orgID))
}
