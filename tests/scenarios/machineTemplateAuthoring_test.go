package scenarios_test

// Pins CanAuthorMachineTemplates, the one answer to "may this user author
// machine templates in this organization": the platform switch, the role in
// the organization and the plan that applies there, all three.

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	configModels "soli/formations/src/configuration/models"
	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

func switchMachineTemplates(t *testing.T, db *gorm.DB, on bool) {
	t.Helper()
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.MachineTemplatesFeatureKey, Name: "x", Enabled: on}).Error)
}

// seedTemplateAuthor makes a user with the given role in a team organization
// that holds no subscription, so the user's own plan applies there.
func seedTemplateAuthor(t *testing.T, db *gorm.DB, role orgModels.OrganizationMemberRole, planAllows bool) (string, uuid.UUID) {
	t.Helper()
	orgID := createTestOrg(t, db, "someone-else")
	return seedTemplateAuthorIn(t, db, orgID, role, planAllows), orgID
}

// seedTemplateAuthorIn is seedTemplateAuthor in an organization that exists.
// The plan writes labs either way: planAllows is about machine templates.
func seedTemplateAuthorIn(t *testing.T, db *gorm.DB, orgID uuid.UUID, role orgModels.OrganizationMemberRole, planAllows bool) string {
	t.Helper()
	userID := uuid.NewString() // a Casdoor id, as the audit trail records it
	addOrgMember(t, db, orgID, userID, role)
	plan := &paymentModels.SubscriptionPlan{Name: "plan-" + uuid.NewString()[:8], IsActive: true, MaxCPU: 1000, MaxMemoryMB: 1024,
		LabAuthoringEnabled: true, MachineTemplatesEnabled: planAllows, GroupManagementEnabled: true}
	require.NoError(t, db.Create(plan).Error)
	require.NoError(t, db.Create(&paymentModels.UserSubscription{UserID: userID, SubscriptionPlanID: plan.ID, Status: "active",
		SubscriptionType: "personal", CurrentPeriodStart: time.Now(), CurrentPeriodEnd: time.Now().AddDate(1, 0, 0)}).Error)
	// A learner's plan applies in a team organization as a seat it pays for;
	// a teacher's still applies as their own plan.
	seatPaidByTheOrg(t, db, orgID, userID)
	return userID
}

func TestCanAuthorMachineTemplates_TeacherWithPlanAndSwitch_Allowed(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	userID, orgID := seedTemplateAuthor(t, db, "teacher", true)

	assert.True(t, terminalServices.CanAuthorMachineTemplates(db, userID, []string{"member"}, &orgID))
}

func TestCanAuthorMachineTemplates_AnyMissingCondition_Refused(t *testing.T) {
	cases := []struct {
		name       string
		switchOn   bool
		role       orgModels.OrganizationMemberRole
		planAllows bool
	}{
		{"switch off", false, "teacher", true},
		{"plan without templates", true, "teacher", false},
		{"learner", true, "member", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := freshTestDB(t)
			switchMachineTemplates(t, db, tc.switchOn)
			userID, orgID := seedTemplateAuthor(t, db, tc.role, tc.planAllows)

			assert.False(t, terminalServices.CanAuthorMachineTemplates(db, userID, []string{"member"}, &orgID))
		})
	}
}

func TestCanAuthorMachineTemplates_NoSwitchRow_Refused(t *testing.T) {
	db := freshTestDB(t)
	userID, orgID := seedTemplateAuthor(t, db, "teacher", true)

	assert.False(t, terminalServices.CanAuthorMachineTemplates(db, userID, []string{"member"}, &orgID), "the switch fails closed")
}

func TestCanAuthorMachineTemplates_OutsiderOfTheOrganization_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	userID, _ := seedTemplateAuthor(t, db, "owner", true)
	_, otherOrg := seedTemplateAuthor(t, db, "owner", true)

	assert.False(t, terminalServices.CanAuthorMachineTemplates(db, userID, []string{"member"}, &otherOrg))
}

func TestCanAuthorMachineTemplates_PlatformTemplate_AdministratorsOnly(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	userID, _ := seedTemplateAuthor(t, db, "owner", true)

	assert.False(t, terminalServices.CanAuthorMachineTemplates(db, userID, []string{"member"}, nil))
	assert.True(t, terminalServices.CanAuthorMachineTemplates(db, "admin-1", []string{"administrator"}, nil))
}

func TestCanAuthorMachineTemplates_Administrator_AllowedWhileTheSwitchIsOn(t *testing.T) {
	db := freshTestDB(t)
	_, orgID := seedTemplateAuthor(t, db, "owner", false)

	assert.False(t, terminalServices.CanAuthorMachineTemplates(db, "admin-1", []string{"administrator"}, &orgID))
	switchMachineTemplates(t, db, true)
	assert.True(t, terminalServices.CanAuthorMachineTemplates(db, "admin-1", []string{"administrator"}, &orgID))
}
