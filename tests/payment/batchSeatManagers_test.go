package payment_tests

// Who may hand out and take back a batch's seats: its purchaser, or a manager
// or owner of an organization the batch belongs to (its class's organization,
// else the organizations whose owner bought it). Changing the quantity and
// deleting the batch spend the purchaser's money and stay his alone.

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/mocks"
	orgModels "soli/formations/src/organizations/models"
	"soli/formations/src/payment/models"
	paymentController "soli/formations/src/payment/routes"
	"soli/formations/src/payment/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// linkBatchToClass links the batch to a new class of orgID.
func linkBatchToClass(t *testing.T, db *gorm.DB, batch *models.SubscriptionBatch, orgID uuid.UUID) {
	t.Helper()
	classID := seedClassIn(t, db, orgID, "class-teacher")
	require.NoError(t, db.Model(batch).Update("group_id", classID).Error)
}

// A training organisation's manager hands out the seats a teacher bought for
// one of its classes, though the teacher is no owner of the organization.
func TestAssignLicense_ManagerOfTheClassOrganization_Allowed(t *testing.T) {
	db := freshTestDB(t)
	_, batch, _ := seedBulkLicenseTestData(t, db, "outside-teacher", 2, 0)
	orgID := seedOrgOwning(t, db, "of-formations", "of-owner", nil)
	addOrgMemberWithRole(t, db, orgID, "of-manager", orgModels.OrgRoleManager)
	linkBatchToClass(t, db, batch, orgID)

	license, err := services.NewBulkLicenseService(db).AssignLicense(batch.ID, "of-manager", "learner-1")

	require.NoError(t, err)
	assert.Equal(t, "learner-1", license.UserID)
}

// The batch belongs to the organizations its purchaser OWNS: managing one he
// merely belongs to gives nothing over it.
func TestAssignLicense_ManagerOfAnOrgThePurchaserOnlyBelongsTo_Denied(t *testing.T) {
	db := freshTestDB(t)
	_, batch, _ := seedBulkLicenseTestData(t, db, "member-purchaser", 2, 0)
	orgID := seedOrgOwning(t, db, "school", "school-owner", nil, "member-purchaser")
	addOrgMemberWithRole(t, db, orgID, "school-manager", orgModels.OrgRoleManager)

	_, err := services.NewBulkLicenseService(db).AssignLicense(batch.ID, "school-manager", "learner-1")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")
}

// Running a class is not running the organization's seats: a teacher of the
// class's organization does not hand them out.
func TestAssignLicense_TeacherOfTheClassOrganization_Denied(t *testing.T) {
	db := freshTestDB(t)
	_, batch, _ := seedBulkLicenseTestData(t, db, "outside-teacher", 2, 0)
	orgID := seedOrgOwning(t, db, "of-formations", "of-owner", nil)
	addOrgMemberWithRole(t, db, orgID, "of-teacher", "teacher")
	linkBatchToClass(t, db, batch, orgID)

	_, err := services.NewBulkLicenseService(db).AssignLicense(batch.ID, "of-teacher", "learner-1")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")
}

// A batch linked to a class belongs to the class's organization only: the
// purchaser's own organization does not run it.
func TestAssignLicense_OwnersBatchForAnotherOrgsClass_HisOrgsManagerDenied(t *testing.T) {
	db := freshTestDB(t)
	_, batch, _ := seedBulkLicenseTestData(t, db, "trainer-owner", 2, 0)
	ownOrgID := seedOrgOwning(t, db, "trainer-org", "trainer-owner", nil)
	addOrgMemberWithRole(t, db, ownOrgID, "trainer-org-manager", orgModels.OrgRoleManager)
	linkBatchToClass(t, db, batch, seedOrgOwning(t, db, "client-school", "client-owner", nil))

	_, err := services.NewBulkLicenseService(db).AssignLicense(batch.ID, "trainer-org-manager", "learner-1")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")
}

// seedClassOrgManagingABatch links an outsider's batch to a class of a
// training organisation that has a manager, "of-manager".
func seedClassOrgManagingABatch(t *testing.T, db *gorm.DB, assigned int) (*models.SubscriptionBatch, []models.UserSubscription) {
	t.Helper()
	_, batch, licenses := seedBulkLicenseTestData(t, db, "outside-teacher", 2, assigned)
	orgID := seedOrgOwning(t, db, "of-formations", "of-owner", nil)
	addOrgMemberWithRole(t, db, orgID, "of-manager", orgModels.OrgRoleManager)
	linkBatchToClass(t, db, batch, orgID)
	return batch, licenses
}

// The manager who hands out seats sees the licences, to find the one to take back.
func TestGetBatchLicenses_ManagerOfTheClassOrganization_Allowed(t *testing.T) {
	db := freshTestDB(t)
	batch, _ := seedClassOrgManagingABatch(t, db, 1)

	listed, err := services.NewBulkLicenseService(db).GetBatchLicenses(batch.ID, "of-manager")

	require.NoError(t, err)
	assert.Len(t, *listed, 2)
}

// The manager who hands out a seat takes it back.
func TestRevokeLicense_ManagerOfTheClassOrganization_Allowed(t *testing.T) {
	db := freshTestDB(t)
	_, licenses := seedClassOrgManagingABatch(t, db, 1)

	require.NoError(t, services.NewBulkLicenseService(db).RevokeLicense(licenses[0].ID, "of-manager"))

	var revoked models.UserSubscription
	require.NoError(t, db.First(&revoked, "id = ?", licenses[0].ID).Error)
	assert.Equal(t, "unassigned", revoked.Status)
}

// A manager of an organization that has been deleted no longer runs its
// batches, though his membership row is still active.
func TestCanManageBatchSeats_ManagerOfADeletedOrganization_Denied(t *testing.T) {
	db := freshTestDB(t)
	_, batch, _ := seedBulkLicenseTestData(t, db, "outside-teacher", 2, 0)
	orgID := seedOrgOwning(t, db, "closed-school", "closed-owner", nil)
	addOrgMemberWithRole(t, db, orgID, "closed-manager", orgModels.OrgRoleManager)
	linkBatchToClass(t, db, batch, orgID)
	require.NoError(t, db.Delete(&orgModels.Organization{}, "id = ?", orgID).Error)

	allowed, err := services.CanManageBatchSeats(db, batch, "closed-manager")

	require.NoError(t, err)
	assert.False(t, allowed)
}

// insertRunningTerminal gives userID a running machine filed under orgID (nil
// for his personal space) and returns its session id.
func insertRunningTerminal(t *testing.T, db *gorm.DB, userID string, orgID *uuid.UUID) string {
	t.Helper()
	sessionID := uuid.NewString()
	require.NoError(t, db.Exec(
		`INSERT INTO terminals (id, session_id, user_id, name, state, organization_id, expires_at) VALUES (?, ?, ?, 'machine', 'running', ?, ?)`,
		uuid.NewString(), sessionID, userID, orgID, time.Now().Add(time.Hour)).Error)
	return sessionID
}

// A seat applies only in the organizations its batch belongs to, so taking it
// back stops the learner's machines there and nowhere else (#736).
func TestRevokeLicense_StopsTheLearnersMachinesOnlyWhereTheSeatApplied(t *testing.T) {
	db := freshTestDB(t)
	_, batch, licenses := seedBulkLicenseTestData(t, db, "outside-teacher", 1, 1)
	learner := licenses[0].UserID
	orgID := seedOrgOwning(t, db, "of-formations", "of-owner", nil, learner)
	otherOrgID := seedOrgOwning(t, db, "other-school", "other-owner", nil, learner)
	linkBatchToClass(t, db, batch, orgID)
	inTheOrg := insertRunningTerminal(t, db, learner, &orgID)
	elsewhere := insertRunningTerminal(t, db, learner, &otherOrgID)
	personal := insertRunningTerminal(t, db, learner, nil)

	require.NoError(t, services.NewBulkLicenseService(db).RevokeLicense(licenses[0].ID, "outside-teacher"))

	assert.Equal(t, "revoked", terminalState(t, db, inTheOrg))
	assert.Equal(t, "running", terminalState(t, db, elsewhere))
	assert.Equal(t, "running", terminalState(t, db, personal))
}

// batchLayer2Router serves the batch routes behind the real Layer 2 rules, with
// a handler that answers 200 whenever Layer 2 lets the request through. The
// seat rule's enforcer is wired the way production wires it, by mounting the
// production batch routes.
func batchLayer2Router(t *testing.T, db *gorm.DB) *gin.Engine {
	t.Helper()
	access.RouteRegistry.Reset()
	access.ResetEnforcers()
	t.Cleanup(func() { access.RouteRegistry.Reset(); access.ResetEnforcers() })
	paymentController.RegisterPaymentPermissions(mocks.NewMockEnforcer())
	access.RegisterBuiltinEnforcers(access.NewGormEntityLoader(db), access.NewGormMembershipChecker(db))
	paymentController.BulkLicenseRoutes(gin.New().Group("/api/v1"), db)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", c.GetHeader("X-Test-User"))
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	router.Use(access.Layer2Enforcement())
	passed := func(c *gin.Context) { c.Status(http.StatusOK) }
	batches := router.Group("/api/v1/subscription-batches")
	batches.GET("/:id", passed)
	batches.GET("/:id/licenses", passed)
	batches.POST("/:id/assign", passed)
	batches.DELETE("/:id/licenses/:license_id/revoke", passed)
	batches.PATCH("/:id/quantity", passed)
	batches.DELETE("/:id/permanent", passed)
	return router
}

func batchRequestAs(router *gin.Engine, method, path, userID string) int {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("X-Test-User", userID)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w.Code
}

// batchLayer2World is a class organization's batch, its manager "of-manager",
// a plain member "of-learner", and the routes Layer 2 guards with the seat
// rule (path → method).
func batchLayer2World(t *testing.T) (*gin.Engine, string, map[string]string) {
	t.Helper()
	db := freshTestDB(t)
	_, batch, licenses := seedBulkLicenseTestData(t, db, "outside-teacher", 2, 1)
	orgID := seedOrgOwning(t, db, "of-formations", "of-owner", nil, "of-learner")
	addOrgMemberWithRole(t, db, orgID, "of-manager", orgModels.OrgRoleManager)
	linkBatchToClass(t, db, batch, orgID)
	base := "/api/v1/subscription-batches/" + batch.ID.String()
	seatRoutes := map[string]string{
		base:               http.MethodGet,
		base + "/licenses": http.MethodGet,
		base + "/assign":   http.MethodPost,
		base + "/licenses/" + licenses[0].ID.String() + "/revoke": http.MethodDelete,
	}
	return batchLayer2Router(t, db), base, seatRoutes
}

func TestBatchSeatRoutes_Layer2_ManagerOfTheClassOrganization_Passes(t *testing.T) {
	router, _, seatRoutes := batchLayer2World(t)
	for path, method := range seatRoutes {
		assert.Equal(t, http.StatusOK, batchRequestAs(router, method, path, "of-manager"), "%s %s", method, path)
	}
}

func TestBatchSeatRoutes_Layer2_PlainMember_Refused(t *testing.T) {
	router, _, seatRoutes := batchLayer2World(t)
	for path, method := range seatRoutes {
		assert.Equal(t, http.StatusForbidden, batchRequestAs(router, method, path, "of-learner"), "%s %s", method, path)
	}
}

func TestBatchSeatRoutes_Layer2_Purchaser_Passes(t *testing.T) {
	router, _, seatRoutes := batchLayer2World(t)
	for path, method := range seatRoutes {
		assert.Equal(t, http.StatusOK, batchRequestAs(router, method, path, "outside-teacher"), "%s %s", method, path)
	}
}

// The quantity and the batch itself are the purchaser's money.
func TestBatchMoneyRoutes_Layer2_Manager_Refused(t *testing.T) {
	router, base, _ := batchLayer2World(t)
	assert.Equal(t, http.StatusForbidden, batchRequestAs(router, http.MethodPatch, base+"/quantity", "of-manager"))
	assert.Equal(t, http.StatusForbidden, batchRequestAs(router, http.MethodDelete, base+"/permanent", "of-manager"))
}

// Layer 2 judges the batch in the path; the service judges the licence's own
// batch, so a licence of a batch the manager does not run stays out of reach
// whatever batch the path names.
func TestRevokeLicense_LicenceOfAForeignBatch_Denied(t *testing.T) {
	db := freshTestDB(t)
	_, ownBatch, _ := seedBulkLicenseTestData(t, db, "outside-teacher", 1, 0)
	orgID := seedOrgOwning(t, db, "of-formations", "of-owner", nil)
	addOrgMemberWithRole(t, db, orgID, "of-manager", orgModels.OrgRoleManager)
	linkBatchToClass(t, db, ownBatch, orgID)
	_, _, foreign := seedBulkLicenseTestData(t, db, "stranger-trainer", 1, 1)

	err := services.NewBulkLicenseService(db).RevokeLicense(foreign[0].ID, "of-manager")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")
}
