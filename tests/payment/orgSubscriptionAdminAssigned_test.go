// tests/payment/orgSubscriptionAdminAssigned_test.go
//
// An organization's plan is assigned by a platform administrator, never picked
// by the organization. #450 refused paid self-service org plans, since no Stripe
// checkout carries organization_id. #724 closed the route to everyone but
// administrators, because a free unlisted plan could be picked by id. What
// remains is the "contact us" path: an administrator assigns any
// group-management plan, and it is active at once.
package payment_tests

import (
	"testing"

	entityManagementModels "soli/formations/src/entityManagement/models"
	organizationModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/models"
	"soli/formations/src/payment/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedOrgForSubscription(t *testing.T, db *gorm.DB, userID string) *organizationModels.Organization {
	t.Helper()
	org := &organizationModels.Organization{
		BaseModel:        entityManagementModels.BaseModel{ID: uuid.New()},
		Name:             "some-corp",
		DisplayName:      "Some Corp",
		OwnerUserID:      userID,
		IsActive:         true,
		OrganizationType: organizationModels.OrgTypeTeam,
	}
	require.NoError(t, db.Omit("Metadata").Create(org).Error)
	return org
}

// seedPlan creates a plan suitable for assigning to an ORGANIZATION.
//
// GroupManagementEnabled is set because that is now the rule for org-assignable
// plans (#458): an organization's plan overrides its members' own, so an
// individual plan landing there silently downgrades everyone. Tests that need a
// plan which must be REFUSED should build it inline rather than widening this
// helper.
func seedGroupPlan(t *testing.T, db *gorm.DB, name string, amount int64) *models.SubscriptionPlan {
	return seedPlan(t, db, models.SubscriptionPlan{Name: name, PriceAmount: amount, GroupManagementEnabled: true})
}

// TestPaidOrgSubscription_AdminAssignedStillWorks — the "contact us" path for
// structures must be untouched. This is how a school gets its bespoke plan.
func TestPaidOrgSubscription_AdminAssignedStillWorks(t *testing.T) {
	db := freshTestDB(t)
	userID := "school-owner"
	org := seedOrgForSubscription(t, db, userID)
	bespoke := seedGroupPlan(t, db, "École / OF", 49900)

	sub, err := services.NewOrganizationSubscriptionService(db).
		CreateOrganizationSubscription(org.ID, bespoke.ID)

	require.NoError(t, err)
	require.NotNil(t, sub)
	assert.Equal(t, "active", sub.Status,
		"admin assignment bypasses Stripe entirely — that is the whole point of 'contact us'")
}
