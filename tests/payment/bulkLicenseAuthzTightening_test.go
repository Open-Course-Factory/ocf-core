// tests/payment/bulkLicenseAuthzTightening_test.go
//
// Failing tests (TDD red phase) for GitLab issue #257 — bulk-license
// authorization tightening.
//
// Two layered bugs are exercised here:
//
//  1. Service-level canUserAccessBatch is too permissive on destructive
//     operations: any regular "member" of a shared team organization can
//     permanently delete a batch, mutate its quantity, assign, or revoke
//     licenses. Access to these destructive operations must be restricted
//     to purchaser OR org manager+/owner.
//
//  2. Layer 2 RouteRegistry entries for SubscriptionBatch declare
//     Field: "PurchaserID" but the model field is "PurchaserUserID".
//     The declarative Layer-2 check therefore cannot resolve ownership.
//
// Tests are written at the public-API level (service methods + registry
// inspection). The rule they pin is services.CanManageBatchSeats for seeing,
// assigning and revoking, and the purchaser alone for quantity and deletion.
package payment_tests

import (
	"testing"
	"time"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/mocks"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/models"
	paymentController "soli/formations/src/payment/routes"
	"soli/formations/src/payment/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedSharedTeamOrg creates a "team" organization with the given purchaser
// (as owner) and an additional member at the specified role.
func seedSharedTeamOrg(t *testing.T, db *gorm.DB, purchaserID, otherUserID string, otherRole orgModels.OrganizationMemberRole) *orgModels.Organization {
	t.Helper()
	org := orgModels.Organization{
		Name:             "team-" + otherUserID,
		DisplayName:      "Team " + otherUserID,
		OwnerUserID:      purchaserID,
		OrganizationType: "team",
		IsActive:         true,
	}
	require.NoError(t, db.Omit("Metadata").Create(&org).Error)

	// Purchaser is the owner of the team org
	require.NoError(t, db.Omit("Metadata").Create(&orgModels.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         purchaserID,
		Role:           orgModels.OrgRoleOwner,
		JoinedAt:       time.Now(),
		IsActive:       true,
	}).Error)

	// Other user joins at the requested role
	require.NoError(t, db.Omit("Metadata").Create(&orgModels.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         otherUserID,
		Role:           otherRole,
		JoinedAt:       time.Now(),
		IsActive:       true,
	}).Error)

	return &org
}

// -----------------------------------------------------------------------------
// Read-lenient baseline (confirm we keep reads open to co-org members)
// -----------------------------------------------------------------------------

// Seeing a batch follows the rule on handing out its seats: a plain member
// of the owner's organization acts on none of them, and sees none.
func TestGetAccessibleBatchByID_PlainMemberOfTheOwnersOrg_Denied(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "read-purchaser-01"
	memberID := "read-member-01"

	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 3, 0)
	seedSharedTeamOrg(t, db, purchaserID, memberID, orgModels.OrgRoleMember)

	_, err := svc.GetAccessibleBatchByID(batch.ID, memberID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")
	batches, err := svc.GetAccessibleBatches(memberID)
	require.NoError(t, err)
	assert.Empty(t, *batches)
}

// TestCanUserReadBatch_UnrelatedUser_Denied — a user with no link to the
// purchaser cannot read the batch.
func TestCanUserReadBatch_UnrelatedUser_Denied(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "read-purchaser-02"
	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 3, 0)

	_, err := svc.GetAccessibleBatchByID(batch.ID, "stranger-user")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")
}

// -----------------------------------------------------------------------------
// Manage-strict tests (these are the real bug fix)
// -----------------------------------------------------------------------------

// TestCanUserManageBatch_Purchaser_Allowed — the purchaser can manage
// (destructive ops) their own batch. Exercised through PermanentlyDeleteBatch.
func TestCanUserManageBatch_Purchaser_Allowed(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "manage-purchaser-01"
	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 3, 0)

	// UpdateBatchQuantity calls Stripe; reducing below assigned hits the
	// pre-Stripe guard and proves we got past the authorization check.
	// With 0 assigned, newQuantity < assignedQuantity is impossible, so we
	// instead use PermanentlyDeleteBatch with StripeSubscriptionID left as
	// the fake value — the cancel call logs a warning but is non-blocking.
	// To avoid touching Stripe, blank the Stripe ID on the seeded batch.
	require.NoError(t, db.Model(&models.SubscriptionBatch{}).
		Where("id = ?", batch.ID).
		Update("stripe_subscription_id", "").Error)

	err := svc.PermanentlyDeleteBatch(batch.ID, purchaserID)
	require.NoError(t, err)

	// Batch must be fully deleted (Unscoped delete)
	var count int64
	db.Unscoped().Model(&models.SubscriptionBatch{}).
		Where("id = ?", batch.ID).
		Count(&count)
	assert.Equal(t, int64(0), count, "batch should be hard-deleted by purchaser")
}

// An owner of an organization the purchaser manages may hand out nothing he
// did not buy for it, and never changes the quantity: the purchaser pays.
func TestUpdateBatchQuantity_OrgOwnerWhoDidNotBuy_Denied(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "manage-purchaser-owner-01"
	otherOwnerID := "manage-other-owner-01"

	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 3, 0)

	// Shared team org where purchaser joins as manager and "other" is owner.
	org := orgModels.Organization{
		Name:             "team-two-owners",
		DisplayName:      "Team Two Owners",
		OwnerUserID:      otherOwnerID,
		OrganizationType: "team",
		IsActive:         true,
	}
	require.NoError(t, db.Omit("Metadata").Create(&org).Error)
	require.NoError(t, db.Omit("Metadata").Create(&orgModels.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         purchaserID,
		Role:           orgModels.OrgRoleManager,
		JoinedAt:       time.Now(),
		IsActive:       true,
	}).Error)
	require.NoError(t, db.Omit("Metadata").Create(&orgModels.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         otherOwnerID,
		Role:           orgModels.OrgRoleOwner,
		JoinedAt:       time.Now(),
		IsActive:       true,
	}).Error)

	// UpdateBatchQuantity to a value below assignedQuantity triggers a
	// pre-Stripe guard and proves the authorization check passed.
	// With 0 assigned, we test "reduce to current" is a no-op success.
	err := svc.UpdateBatchQuantity(batch.ID, otherOwnerID, 3)
	require.Error(t, err, "the quantity is what the purchaser pays for: his alone")
	assert.Contains(t, err.Error(), "access denied")
}

// A manager of the organization whose owner bought the batch hands out its
// seats.
func TestAssignLicense_ManagerOfTheOrgWhoseOwnerBought_Allowed(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "manage-purchaser-mgr-01"
	managerID := "manage-other-manager-01"

	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 3, 0)
	seedSharedTeamOrg(t, db, purchaserID, managerID, orgModels.OrgRoleManager)

	_, err := svc.AssignLicense(batch.ID, managerID, "learner-of-the-org")
	require.NoError(t, err)
}

// TestCanUserManageBatch_TeamOrgMember_Denied — THE BUG: a regular member
// of a shared team org is granted destructive access today. After the fix,
// this must return an authorization error.
func TestCanUserManageBatch_TeamOrgMember_Denied(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "manage-purchaser-member-01"
	memberID := "manage-other-member-01"

	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 3, 0)
	seedSharedTeamOrg(t, db, purchaserID, memberID, orgModels.OrgRoleMember)

	// No-op quantity update (same qty). Currently: auth passes (bug),
	// difference==0 early return, no error. After fix: auth fails here.
	err := svc.UpdateBatchQuantity(batch.ID, memberID, 3)
	require.Error(t, err, "regular org member must NOT be allowed to manage a batch (bug)")
	assert.Contains(t, err.Error(), "access denied")
}

// TestCanUserManageBatch_UnrelatedUser_Denied — an unrelated user gets a
// plain access denied.
func TestCanUserManageBatch_UnrelatedUser_Denied(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "manage-purchaser-unrelated-01"
	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 3, 0)

	err := svc.UpdateBatchQuantity(batch.ID, "unrelated-user", 3)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")
}

// -----------------------------------------------------------------------------
// End-to-end attack demonstrations — full service calls with a "member" user
// -----------------------------------------------------------------------------

// TestBulkLicenseService_MemberCannot_PermanentlyDeleteBatch — a team-org
// "member" (not purchaser, not manager+) must NOT be able to permanently
// delete a batch. Today they can — this is the real-world attack this fix
// closes.
func TestBulkLicenseService_MemberCannot_PermanentlyDeleteBatch(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "attacked-purchaser-del-01"
	attackerID := "attacker-member-del-01"

	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 5, 0)
	seedSharedTeamOrg(t, db, purchaserID, attackerID, orgModels.OrgRoleMember)

	// Blank the Stripe subscription ID so the (currently-reachable) Stripe
	// cancel call is a no-op. After the fix, the auth check fails BEFORE
	// the Stripe step anyway, so this is harmless either way.
	require.NoError(t, db.Model(&models.SubscriptionBatch{}).
		Where("id = ?", batch.ID).
		Update("stripe_subscription_id", "").Error)

	err := svc.PermanentlyDeleteBatch(batch.ID, attackerID)
	require.Error(t, err, "regular org member must not be allowed to delete")
	assert.Contains(t, err.Error(), "access denied")

	// Verify the batch still exists in the DB (not hard-deleted).
	var count int64
	db.Unscoped().Model(&models.SubscriptionBatch{}).
		Where("id = ?", batch.ID).
		Count(&count)
	assert.Equal(t, int64(1), count, "batch must NOT be deleted when auth fails")
}

// TestBulkLicenseService_MemberCannot_UpdateBatchQuantity — a team-org
// "member" must NOT be able to scale the batch quantity (which would
// inflate the purchaser's Stripe bill).
func TestBulkLicenseService_MemberCannot_UpdateBatchQuantity(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "attacked-purchaser-qty-01"
	attackerID := "attacker-member-qty-01"

	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 5, 0)
	seedSharedTeamOrg(t, db, purchaserID, attackerID, orgModels.OrgRoleMember)

	originalQty := batch.TotalQuantity

	err := svc.UpdateBatchQuantity(batch.ID, attackerID, 500)
	require.Error(t, err, "regular org member must not be allowed to scale the batch")
	assert.Contains(t, err.Error(), "access denied")

	// Confirm quantity unchanged.
	var fresh models.SubscriptionBatch
	require.NoError(t, db.First(&fresh, batch.ID).Error)
	assert.Equal(t, originalQty, fresh.TotalQuantity, "total quantity must be unchanged")
}

// TestBulkLicenseService_MemberCannot_AssignLicense — a team-org "member"
// must NOT be able to assign licenses from someone else's batch.
func TestBulkLicenseService_MemberCannot_AssignLicense(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "attacked-purchaser-assign-01"
	attackerID := "attacker-member-assign-01"

	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 5, 0)
	seedSharedTeamOrg(t, db, purchaserID, attackerID, orgModels.OrgRoleMember)

	_, err := svc.AssignLicense(batch.ID, attackerID, "some-random-target")
	require.Error(t, err, "regular org member must not be allowed to assign licenses")
	assert.Contains(t, err.Error(), "access denied")

	// Batch must still show 0 assigned.
	var fresh models.SubscriptionBatch
	require.NoError(t, db.First(&fresh, batch.ID).Error)
	assert.Equal(t, 0, fresh.AssignedQuantity)
}

// TestBulkLicenseService_MemberCannot_RevokeLicense — a team-org "member"
// must NOT be able to revoke an assigned license.
func TestBulkLicenseService_MemberCannot_RevokeLicense(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "attacked-purchaser-revoke-01"
	attackerID := "attacker-member-revoke-01"

	// 5 licenses, 2 of which are assigned.
	_, _, licenses := seedBulkLicenseTestData(t, db, purchaserID, 5, 2)
	seedSharedTeamOrg(t, db, purchaserID, attackerID, orgModels.OrgRoleMember)

	assignedLicense := licenses[0]
	originalUserID := assignedLicense.UserID
	require.NotEmpty(t, originalUserID, "test precondition: license must be assigned")

	err := svc.RevokeLicense(assignedLicense.ID, attackerID)
	require.Error(t, err, "regular org member must not be allowed to revoke licenses")
	assert.Contains(t, err.Error(), "access denied")

	// Confirm the assignment is still there.
	var fresh models.UserSubscription
	require.NoError(t, db.First(&fresh, assignedLicense.ID).Error)
	assert.Equal(t, originalUserID, fresh.UserID, "license assignment must be unchanged")
	assert.Equal(t, "active", fresh.Status)
}

// A manager hands out seats; he does not spend the purchaser's money.
func TestBulkLicenseService_ManagerCannot_UpdateBatchQuantity(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "allowed-purchaser-mgr-02"
	managerID := "allowed-manager-mgr-02"

	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 3, 0)
	seedSharedTeamOrg(t, db, purchaserID, managerID, orgModels.OrgRoleManager)

	err := svc.UpdateBatchQuantity(batch.ID, managerID, 3)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")
}

// TestCanUserManageBatch_TwoSharedOrgs_ManagerRoleWins — the requester shares
// TWO team orgs the purchaser owns: one where the requester is a regular
// member, one where the requester is a manager. The manager role in the
// second org must grant seat management (any single manager+ row wins).
//
// This guards against a regression where the auth check returns on the first
// role scanned (e.g. early-return or LIMIT 1) and happens to pick the member
// row, causing a false denial.
func TestCanUserManageBatch_TwoSharedOrgs_ManagerRoleWins(t *testing.T) {
	db := freshTestDB(t)
	svc := services.NewBulkLicenseService(db)

	purchaserID := "multi-org-purchaser-01"
	requesterID := "multi-org-requester-01"

	_, batch, _ := seedBulkLicenseTestData(t, db, purchaserID, 3, 0)

	// Org A: requester is a regular member (no mgmt rights from this row).
	seedSharedTeamOrg(t, db, purchaserID, requesterID, orgModels.OrgRoleMember)

	// Org B: requester is a manager (this row MUST grant mgmt rights).
	// We build a second independent team org the purchaser also belongs to
	// (as owner) and the requester joins as manager.
	orgB := orgModels.Organization{
		Name:             "team-second-org-" + requesterID,
		DisplayName:      "Team Second Org",
		OwnerUserID:      purchaserID,
		OrganizationType: "team",
		IsActive:         true,
	}
	require.NoError(t, db.Omit("Metadata").Create(&orgB).Error)
	require.NoError(t, db.Omit("Metadata").Create(&orgModels.OrganizationMember{
		OrganizationID: orgB.ID,
		UserID:         purchaserID,
		Role:           orgModels.OrgRoleOwner,
		JoinedAt:       time.Now(),
		IsActive:       true,
	}).Error)
	require.NoError(t, db.Omit("Metadata").Create(&orgModels.OrganizationMember{
		OrganizationID: orgB.ID,
		UserID:         requesterID,
		Role:           orgModels.OrgRoleManager,
		JoinedAt:       time.Now(),
		IsActive:       true,
	}).Error)

	// If the authz incorrectly picks the "member" row from org A and denies,
	// we'd see "access denied" here.
	_, err := svc.AssignLicense(batch.ID, requesterID, "learner-of-org-b")
	require.NoError(t, err, "manager role in a second org the purchaser owns must grant seat management")
}

// -----------------------------------------------------------------------------
// Layer-2 permissions registry test — field name mismatch
// -----------------------------------------------------------------------------

// TestPermissions_SubscriptionBatch_UsesCorrectFieldName verifies that all
// RouteRegistry entries targeting the SubscriptionBatch entity reference
// "PurchaserUserID" — the actual model field — and never "PurchaserID",
// which does not exist on the model.
func TestPermissions_SubscriptionBatch_UsesCorrectFieldName(t *testing.T) {
	// Reset the shared registry so this test is deterministic regardless
	// of other tests that may have mutated it.
	access.RouteRegistry.Reset()
	t.Cleanup(func() { access.RouteRegistry.Reset() })

	// Register only payment permissions.
	mockEnforcer := mocks.NewMockEnforcer()
	paymentController.RegisterPaymentPermissions(mockEnforcer)

	ref := access.RouteRegistry.GetReference()

	var subscriptionBatchRoutes []access.RoutePermission
	for _, category := range ref.Categories {
		for _, route := range category.Routes {
			if route.Access.Type == access.EntityOwner && route.Access.Entity == "SubscriptionBatch" {
				subscriptionBatchRoutes = append(subscriptionBatchRoutes, route)
			}
		}
	}

	require.NotEmpty(t, subscriptionBatchRoutes,
		"expected at least one RouteRegistry entry for SubscriptionBatch EntityOwner")

	for _, route := range subscriptionBatchRoutes {
		// The model field is PurchaserUserID. Using PurchaserID silently
		// breaks the declarative Layer-2 ownership check.
		assert.NotEqual(t, "PurchaserID", route.Access.Field,
			"route %s %s: Access.Field must not be 'PurchaserID' — use 'PurchaserUserID' (matches model)",
			route.Method, route.Path)
		assert.Equal(t, "PurchaserUserID", route.Access.Field,
			"route %s %s: Access.Field must be 'PurchaserUserID' (matches SubscriptionBatch model)",
			route.Method, route.Path)
	}
}
