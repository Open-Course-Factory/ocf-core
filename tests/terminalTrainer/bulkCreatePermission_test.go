package terminalTrainer_tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/terminalTrainer/dto"
	terminalController "soli/formations/src/terminalTrainer/routes"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupBulkCreateTestDB returns a fresh shared DB with all rows cleaned.
// All tables (including subscription plans) are now migrated once in TestMain.
func setupBulkCreateTestDB(t *testing.T) *gorm.DB {
	return freshTestDB(t)
}

// createTestGroup creates a test class group using raw SQL to avoid JSONB issues with SQLite.
// It writes no owner row, and owner_user_id grants nothing: a test whose
// caller must manage the class adds the creator's owner row.
func createTestGroup(t *testing.T, db *gorm.DB, ownerUserID string) *groupModels.ClassGroup {
	id := uuid.New()
	err := db.Exec(
		`INSERT INTO class_groups (id, created_at, updated_at, name, display_name, owner_user_id, max_members) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id.String(), time.Now(), time.Now(), "test-group", "Test Group", ownerUserID, 50,
	).Error
	require.NoError(t, err)

	var group groupModels.ClassGroup
	err = db.First(&group, "id = ?", id).Error
	require.NoError(t, err)
	return &group
}

// addGroupMember adds a member to a group using raw SQL to avoid JSONB issues with SQLite.
// Members are set as inactive by default to avoid triggering Casdoor API calls during terminal creation.
func addGroupMember(t *testing.T, db *gorm.DB, groupID uuid.UUID, userID string, role groupModels.GroupMemberRole) {
	id := uuid.New()
	err := db.Exec(
		`INSERT INTO group_members (id, created_at, updated_at, group_id, user_id, role, is_active, joined_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id.String(), time.Now(), time.Now(), groupID.String(), userID, string(role), false, time.Now(),
	).Error
	require.NoError(t, err)
}

// createTestPlanAndSubscription creates a subscription plan and user subscription for testing
func createTestPlanAndSubscription(t *testing.T, db *gorm.DB, userID string) *paymentModels.SubscriptionPlan {
	// Build via GORM so the column list stays aligned with the model
	// (raw INSERTs broke during the dual-mode → budget cleanup).
	plan := &paymentModels.SubscriptionPlan{
		Name:                      "Test Plan",
		IsActive:                  true,
		MaxCPU:                    20000, // 5 × XL (4000 mCPU each)
		MaxMemoryMB:               20480,
		MaxSessionDurationMinutes: 60,
	}
	require.NoError(t, db.Create(plan).Error)

	subID := uuid.New()
	err := db.Exec(
		`INSERT INTO user_subscriptions (id, created_at, updated_at, user_id, subscription_plan_id, status) VALUES (?, ?, ?, ?, ?, ?)`,
		subID.String(), time.Now(), time.Now(), userID, plan.ID.String(), "active",
	).Error
	require.NoError(t, err)

	return plan
}

func setupBulkCreateRouter(db *gorm.DB, userID string, userRoles []string, plan *paymentModels.SubscriptionPlan) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()

	ctrl := terminalController.NewTerminalController(db)

	// Mock auth middleware
	router.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", userRoles)
		c.Next()
	})

	// Mock subscription middleware - inject plan into context
	router.Use(func(c *gin.Context) {
		if plan != nil {
			c.Set("subscription_plan", plan)
			c.Set("has_active_subscription", true)
		}
		c.Next()
	})

	router.POST("/class-groups/:id/bulk-create-terminals", ctrl.BulkCreateTerminalsForGroup)

	return router
}

func TestBulkCreate_GroupOwner_Allowed(t *testing.T) {
	db := setupBulkCreateTestDB(t)
	ownerID := "owner-user-id"
	group := createTestGroup(t, db, ownerID)
	// The owner's active roster row, as the class create hook writes it.
	addGroupMember(t, db, group.ID, ownerID, groupModels.GroupMemberRoleOwner)
	require.NoError(t, db.Exec(`UPDATE group_members SET is_active = ? WHERE user_id = ?`, true, ownerID).Error)
	plan := createTestPlanAndSubscription(t, db, ownerID)

	router := setupBulkCreateRouter(db, ownerID, []string{"member"}, plan)

	body := `{"terms": "accepted"}`
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code, "Group owner should be allowed")

	var response dto.BulkCreateTerminalsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	assert.Equal(t, 0, response.TotalMembers, "the owner's own row is staff: a bulk start starts the learners only")
}

// owner_user_id alone, without an active owner row, grants nothing.
func TestBulkCreate_OwnerColumnWithoutRosterRow_Denied(t *testing.T) {
	db := setupBulkCreateTestDB(t)
	ownerID := "owner-user-id"
	group := createTestGroup(t, db, ownerID)
	plan := createTestPlanAndSubscription(t, db, ownerID)

	router := setupBulkCreateRouter(db, ownerID, []string{"member"}, plan)

	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(`{"terms": "accepted"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

func TestBulkCreate_GroupAdmin_Allowed(t *testing.T) {
	db := setupBulkCreateTestDB(t)
	ownerID := "owner-user-id"
	adminID := "admin-user-id"
	group := createTestGroup(t, db, ownerID)
	addGroupMember(t, db, group.ID, adminID, groupModels.GroupMemberRoleManager)
	// Only an active manager manages the class: a removed one is refused, the
	// same rule as the route's GroupRole gate.
	require.NoError(t, db.Exec(`UPDATE group_members SET is_active = ? WHERE user_id = ?`, true, adminID).Error)
	plan := createTestPlanAndSubscription(t, db, adminID)

	router := setupBulkCreateRouter(db, adminID, []string{"member"}, plan)

	body := `{"terms": "accepted"}`
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code, "Group admin should be allowed")
}

func TestBulkCreate_SystemAdmin_Allowed(t *testing.T) {
	db := setupBulkCreateTestDB(t)
	ownerID := "owner-user-id"
	sysAdminID := "sys-admin-user-id"
	group := createTestGroup(t, db, ownerID)
	plan := createTestPlanAndSubscription(t, db, sysAdminID)

	// System admin is NOT the group owner and NOT a group member
	router := setupBulkCreateRouter(db, sysAdminID, []string{"administrator"}, plan)

	body := `{"terms": "accepted"}`
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code, "System administrator should be allowed to bulk create terminals")

	var response dto.BulkCreateTerminalsResponse
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)
	assert.True(t, response.Success)
}

func TestBulkCreate_RegularMember_Denied(t *testing.T) {
	db := setupBulkCreateTestDB(t)
	ownerID := "owner-user-id"
	memberID := "regular-member-id"
	group := createTestGroup(t, db, ownerID)
	addGroupMember(t, db, group.ID, memberID, groupModels.GroupMemberRoleMember)
	plan := createTestPlanAndSubscription(t, db, memberID)

	router := setupBulkCreateRouter(db, memberID, []string{"member"}, plan)

	body := `{"terms": "accepted"}`
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, "Regular member should be denied")
}

func TestBulkCreate_NonMember_Denied(t *testing.T) {
	db := setupBulkCreateTestDB(t)
	ownerID := "owner-user-id"
	outsiderID := "outsider-user-id"
	group := createTestGroup(t, db, ownerID)
	plan := createTestPlanAndSubscription(t, db, outsiderID)

	// User is not a member and not an admin
	router := setupBulkCreateRouter(db, outsiderID, []string{"member"}, plan)

	body := `{"terms": "accepted"}`
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, "Non-member non-admin should be denied")
}

func TestBulkCreate_NoSubscription_Returns403(t *testing.T) {
	db := setupBulkCreateTestDB(t)
	ownerID := "owner-user-id"
	group := createTestGroup(t, db, ownerID)

	// No plan injected (nil) - simulates no active subscription
	router := setupBulkCreateRouter(db, ownerID, []string{"member"}, nil)

	body := `{"terms": "accepted"}`
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, "Should return 403 when no subscription")
}

// The creator's authority over a class of a deleted organization ended with
// the organization. Reproduces the cascade's observable result (organization
// soft-deleted, roster inactive); the route's GroupRole gate is not mounted here.
func TestBulkCreate_CreatorOfClassOfDeletedOrganization_Denied(t *testing.T) {
	db := setupBulkCreateTestDB(t)
	ownerID := "owner-user-id"
	org := orgModels.Organization{Name: "gone", DisplayName: "Gone", OwnerUserID: "org-owner", OrganizationType: orgModels.OrgTypeTeam, IsActive: true}
	require.NoError(t, db.Omit("Metadata", "AllowedBackends", "Members", "Groups").Create(&org).Error)
	group := createTestGroup(t, db, ownerID)
	require.NoError(t, db.Exec(`UPDATE class_groups SET organization_id = ? WHERE id = ?`, org.ID.String(), group.ID.String()).Error)
	addGroupMember(t, db, group.ID, ownerID, groupModels.GroupMemberRoleOwner)
	require.NoError(t, db.Delete(&orgModels.Organization{}, "id = ?", org.ID).Error)
	plan := createTestPlanAndSubscription(t, db, ownerID)

	router := setupBulkCreateRouter(db, ownerID, []string{"member"}, plan)
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(`{"terms": "accepted"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

// bulkCreateAsOrgClassCreator seeds a class of an organization created by
// ownerID, with ownerID's OWNER roster row active, optionally deletes the
// organization, and runs the bulk create as ownerID.
func bulkCreateAsOrgClassCreator(t *testing.T, deleteOrg bool) *httptest.ResponseRecorder {
	t.Helper()
	db := setupBulkCreateTestDB(t)
	ownerID := "owner-user-id"
	org := orgModels.Organization{Name: "org", DisplayName: "Org", OwnerUserID: "org-owner", OrganizationType: orgModels.OrgTypeTeam, IsActive: true}
	require.NoError(t, db.Omit("Metadata", "AllowedBackends", "Members", "Groups").Create(&org).Error)
	group := createTestGroup(t, db, ownerID)
	require.NoError(t, db.Exec(`UPDATE class_groups SET organization_id = ? WHERE id = ?`, org.ID.String(), group.ID.String()).Error)
	addGroupMember(t, db, group.ID, ownerID, groupModels.GroupMemberRoleOwner)
	require.NoError(t, db.Exec(`UPDATE group_members SET is_active = ? WHERE user_id = ?`, true, ownerID).Error)
	if deleteOrg {
		require.NoError(t, db.Delete(&orgModels.Organization{}, "id = ?", org.ID).Error)
	}
	plan := createTestPlanAndSubscription(t, db, ownerID)

	router := setupBulkCreateRouter(db, ownerID, []string{"member"}, plan)
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(`{"terms": "accepted"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

// The creator's owner seat on the roster does not outlive the organization:
// a class of a deleted organization is managed by administrators only.
func TestBulkCreate_CreatorOfClassOfDeletedOrganization_ActiveOwnerRow_Denied(t *testing.T) {
	w := bulkCreateAsOrgClassCreator(t, true)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

func TestBulkCreate_CreatorOfClassOfLiveOrganization_ActiveOwnerRow_Allowed(t *testing.T) {
	w := bulkCreateAsOrgClassCreator(t, false)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// A trainer's recording choice is sent as JSON; it must reach tt-backend for
// each member's session.
func TestBulkCreate_RecordingEnabledInTheRequest_ReachesTTBackend(t *testing.T) {
	srv, rec := startComposedSessionTTServer(t)
	defer srv.Close()
	configureTTServer(t, srv.URL)

	db := setupBulkCreateTestDB(t)
	ownerID, memberID := "bulk-rec-owner", "bulk-rec-member"
	group := createTestGroup(t, db, ownerID)
	addActiveGroupMember(t, db, group.ID, memberID, groupModels.GroupMemberRoleMember)
	_, err := createTestUserKey(db, memberID)
	require.NoError(t, err)

	addActiveGroupMember(t, db, group.ID, ownerID, groupModels.GroupMemberRoleOwner) // the creator's row, as the create hook writes it
	router := setupBulkCreateRouter(db, ownerID, []string{"member"}, makePlan(false))

	body := `{"terms": "accepted", "instance_type": "ubuntu-24.04", "recording_enabled": 1}`
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 1, rec.calls, w.Body.String())
	assert.Equal(t, float64(1), rec.gotBody["recording_enabled"])
}

// A manager whose plan runs labs in the browser only (a lapsed trainer back on
// the free plan) starts no machines on the servers for the group: the bulk
// path refuses as the machines menu does (needs_paid_plan).
func TestBulkCreate_BrowserOnlyPlan_AnswersNeedsPaidPlan(t *testing.T) {
	db := setupBulkCreateTestDB(t)
	ownerID := "browser-only-owner"
	group := createTestGroup(t, db, ownerID)
	plan := createTestPlanAndSubscription(t, db, ownerID)
	plan.LocalMachines = paymentModels.LocalMachinesBrowserOnly

	router := setupBulkCreateRouter(db, ownerID, []string{"member"}, plan)

	body := `{"terms": "accepted", "instance_type": "debian"}`
	req := httptest.NewRequest("POST", "/class-groups/"+group.ID.String()+"/bulk-create-terminals", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	assert.Equal(t, "needs_paid_plan", payload["reason"])
}
