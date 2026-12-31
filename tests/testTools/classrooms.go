package test_tools

import (
	"testing"
	"time"

	entityManagementModels "soli/formations/src/entityManagement/models"
	paymentModels "soli/formations/src/payment/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// GrantOrgClassrooms gives the organization an active plan that allows
// classes: the school shape, where every member inherits it and only the role
// separates staff from students.
func GrantOrgClassrooms(t *testing.T, db *gorm.DB, orgID uuid.UUID) {
	t.Helper()
	plan := paymentModels.SubscriptionPlan{
		BaseModel: entityManagementModels.BaseModel{ID: uuid.New()},
		Name:      "Ecole / OF", Priority: 30, IsActive: true, GroupManagementEnabled: true,
	}
	require.NoError(t, db.Create(&plan).Error)
	require.NoError(t, db.Create(&paymentModels.OrganizationSubscription{
		BaseModel:      entityManagementModels.BaseModel{ID: uuid.New()},
		OrganizationID: orgID, SubscriptionPlanID: plan.ID, StripeCustomerID: "cus_test_school_" + orgID.String()[:8], Status: "active",
		CurrentPeriodStart: time.Now().Add(-time.Hour), CurrentPeriodEnd: time.Now().Add(24 * time.Hour),
	}).Error)
}
