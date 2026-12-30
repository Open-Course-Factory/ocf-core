package payment_tests

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	groupModels "soli/formations/src/groups/models"
	"soli/formations/src/payment/models"
	paymentController "soli/formations/src/payment/routes"
	testTools "soli/formations/tests/testTools"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedSeatBatch is a one-seat batch bought by purchaserID. With a classOwnerID
// it is linked to a class that person owns; with "" it is linked to none.
func seedSeatBatch(t *testing.T, db *gorm.DB, purchaserID, classOwnerID string) (*models.SubscriptionBatch, *uuid.UUID) {
	t.Helper()
	plan := &models.SubscriptionPlan{Name: "Seat Plan", IsActive: true}
	require.NoError(t, db.Create(plan).Error)

	var classID *uuid.UUID
	if classOwnerID != "" {
		class := &groupModels.ClassGroup{Name: "class-730", DisplayName: "Class", OwnerUserID: classOwnerID, MaxMembers: 50}
		class.ID = uuid.New()
		require.NoError(t, db.Omit("Metadata").Create(class).Error)
		joinClass(t, db, class.ID, classOwnerID, groupModels.GroupMemberRoleOwner)
		classID = &class.ID
	}

	batch := &models.SubscriptionBatch{
		PurchaserUserID: purchaserID, SubscriptionPlanID: plan.ID, GroupID: classID,
		TotalQuantity: 1, Status: "active",
		CurrentPeriodStart: time.Now(), CurrentPeriodEnd: time.Now().Add(30 * 24 * time.Hour),
	}
	require.NoError(t, db.Create(batch).Error)
	require.NoError(t, db.Create(&models.UserSubscription{
		PurchaserUserID: &purchaserID, SubscriptionBatchID: &batch.ID, SubscriptionPlanID: plan.ID,
		Status: "unassigned", CurrentPeriodStart: time.Now(), CurrentPeriodEnd: time.Now().Add(30 * 24 * time.Hour),
	}).Error)
	return batch, classID
}

func joinClass(t *testing.T, db *gorm.DB, classID uuid.UUID, userID string, role groupModels.GroupMemberRole) {
	t.Helper()
	require.NoError(t, db.Omit("Metadata").Create(&groupModels.GroupMember{
		GroupID: classID, UserID: userID, Role: role, JoinedAt: time.Now(), IsActive: true,
	}).Error)
}

func newBatchRouter(db *gorm.DB, callerID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	controller := paymentController.NewBulkLicenseController(db, testTools.EmailAccounts{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", callerID)
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	router.POST("/subscription-batches/:id/assign", controller.AssignLicense)
	router.DELETE("/subscription-batches/:id/licenses/:license_id/revoke", controller.RevokeLicense)
	return router
}

func postAssign(router *gin.Engine, batchID uuid.UUID, body map[string]string) *httptest.ResponseRecorder {
	payload, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/subscription-batches/"+batchID.String()+"/assign", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func revokeLicence(t *testing.T, router *gin.Engine, batchID uuid.UUID, licenceID uuid.UUID) {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete,
		"/subscription-batches/"+batchID.String()+"/licenses/"+licenceID.String()+"/revoke", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
}

func classMembersBesides(t *testing.T, db *gorm.DB, classID uuid.UUID, ownerID string) []string {
	t.Helper()
	var members []string
	require.NoError(t, db.Model(&groupModels.GroupMember{}).
		Where("group_id = ? AND user_id <> ?", classID, ownerID).Pluck("user_id", &members).Error)
	return members
}

func assignedLicence(t *testing.T, db *gorm.DB, batchID uuid.UUID) models.UserSubscription {
	t.Helper()
	var licence models.UserSubscription
	require.NoError(t, db.Where("subscription_batch_id = ?", batchID).First(&licence).Error)
	return licence
}

// #730: a stranger's id used to get the seat and the class, whose roster shows
// the manager their email; an unknown id answered "user not found". Both are
// now refused in the same words, or the answer would tell which ids exist.
func TestAssignLicense_StrangerByID_RefusedLikeAnUnknownID(t *testing.T) {
	db := freshTestDB(t)
	purchaserID := "purchaser-730"
	testTools.StartFakeCasdoorUsers(t, 0).AddUser("stranger-730", "Stranger", "stranger", "stranger@example.test")
	batch, classID := seedSeatBatch(t, db, purchaserID, purchaserID)
	router := newBatchRouter(db, purchaserID)

	stranger := postAssign(router, batch.ID, map[string]string{"user_id": "stranger-730"})
	unknown := postAssign(router, batch.ID, map[string]string{"user_id": "unknown-730"})

	assert.Equal(t, http.StatusForbidden, stranger.Code, "body: %s", stranger.Body.String())
	assert.Equal(t, stranger.Code, unknown.Code)
	assert.JSONEq(t, stranger.Body.String(), unknown.Body.String(), "an unknown id and a stranger's must get the same answer")
	assert.Empty(t, classMembersBesides(t, db, *classID, purchaserID))
	assert.Equal(t, "unassigned", assignedLicence(t, db, batch.ID).Status)
}

// The issue's loop: one seat, assign, revoke, assign the next. The second
// person is named by id and must not join the class the first one did.
func TestAssignLicense_AssignRevokeAssignByID_EnrolsNoStranger(t *testing.T) {
	db := freshTestDB(t)
	purchaserID := "purchaser-730-loop"
	testTools.StartFakeCasdoorUsers(t, 0)
	batch, classID := seedSeatBatch(t, db, purchaserID, purchaserID)
	router := newBatchRouter(db, purchaserID)

	first := postAssign(router, batch.ID, map[string]string{"user_email": testTools.AccountEmail("learner-730")})
	require.Equal(t, http.StatusOK, first.Code, "body: %s", first.Body.String())
	revokeLicence(t, router, batch.ID, assignedLicence(t, db, batch.ID).ID)

	next := postAssign(router, batch.ID, map[string]string{"user_id": "stranger-730"})

	assert.Equal(t, http.StatusForbidden, next.Code, "body: %s", next.Body.String())
	assert.Equal(t, []string{"learner-730"}, classMembersBesides(t, db, *classID, purchaserID))
}

func TestAssignLicense_ByEmail_AssignsAndEnrols(t *testing.T) {
	db := freshTestDB(t)
	purchaserID := "purchaser-730-email"
	testTools.StartFakeCasdoorUsers(t, 0)
	batch, classID := seedSeatBatch(t, db, purchaserID, purchaserID)
	router := newBatchRouter(db, purchaserID)

	w := postAssign(router, batch.ID, map[string]string{"user_email": testTools.AccountEmail("learner-730")})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	licence := assignedLicence(t, db, batch.ID)
	assert.Equal(t, "learner-730", licence.UserID)
	assert.Equal(t, "active", licence.Status)
	assert.Equal(t, []string{"learner-730"}, classMembersBesides(t, db, *classID, purchaserID))
}

// Both fields: the email decides, as on the class and organization doors.
func TestAssignLicense_EmailAndID_EmailWins(t *testing.T) {
	db := freshTestDB(t)
	purchaserID := "purchaser-730-both"
	testTools.StartFakeCasdoorUsers(t, 0)
	batch, _ := seedSeatBatch(t, db, purchaserID, purchaserID)
	router := newBatchRouter(db, purchaserID)

	w := postAssign(router, batch.ID, map[string]string{
		"user_email": testTools.AccountEmail("learner-730"), "user_id": "stranger-730",
	})

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "learner-730", assignedLicence(t, db, batch.ID).UserID)
}

// An unknown email answers like the class and organization doors, the shape
// ocf-front's isUnknownMemberEmail reads.
func TestAssignLicense_UnknownEmail_AnswersLikeTheMemberDoors(t *testing.T) {
	db := freshTestDB(t)
	purchaserID := "purchaser-730-unknown"
	batch, _ := seedSeatBatch(t, db, purchaserID, purchaserID)
	router := newBatchRouter(db, purchaserID)

	w := postAssign(router, batch.ID, map[string]string{"user_email": "nobody@example.test"})

	require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	var body struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "ENT004", body.Error.Code)
	assert.Equal(t, "user_email", body.Error.Details["field"])
}

// A batch enrolling in no class takes emails only.
func TestAssignLicense_NoClassBatch_RefusesABareID(t *testing.T) {
	db := freshTestDB(t)
	purchaserID := "purchaser-730-noclass"
	testTools.StartFakeCasdoorUsers(t, 0).AddUser("learner-730", "Learner", "learner", "learner@example.test")
	batch, _ := seedSeatBatch(t, db, purchaserID, "")
	router := newBatchRouter(db, purchaserID)

	w := postAssign(router, batch.ID, map[string]string{"user_id": "learner-730"})

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "unassigned", assignedLicence(t, db, batch.ID).Status)
}

// A batch may be linked to a class its buyer does not run: there a member's id
// must be refused like a stranger's, or the answer tells the buyer who is in it.
func TestAssignLicense_SomeoneElsesClass_RefusesItsMemberByID(t *testing.T) {
	db := freshTestDB(t)
	purchaserID := "purchaser-730-other"
	testTools.StartFakeCasdoorUsers(t, 0).AddUser("learner-730-in", "Learner", "learner", "learner@example.test")
	batch, classID := seedSeatBatch(t, db, purchaserID, "other-teacher-730")
	joinClass(t, db, *classID, "learner-730-in", groupModels.GroupMemberRoleMember)
	router := newBatchRouter(db, purchaserID)

	member := postAssign(router, batch.ID, map[string]string{"user_id": "learner-730-in"})
	stranger := postAssign(router, batch.ID, map[string]string{"user_id": "stranger-730"})

	assert.Equal(t, http.StatusForbidden, member.Code, "body: %s", member.Body.String())
	assert.JSONEq(t, stranger.Body.String(), member.Body.String())
	assert.Equal(t, "unassigned", assignedLicence(t, db, batch.ID).Status)
}

// What the deployed front sends for someone already in the caller's class.
func TestAssignLicense_ClassMemberByID_Assigns(t *testing.T) {
	db := freshTestDB(t)
	purchaserID := "purchaser-730-member"
	testTools.StartFakeCasdoorUsers(t, 0).AddUser("learner-730-in", "Learner", "learner", "learner@example.test")
	batch, classID := seedSeatBatch(t, db, purchaserID, purchaserID)
	joinClass(t, db, *classID, "learner-730-in", groupModels.GroupMemberRoleMember)
	router := newBatchRouter(db, purchaserID)

	w := postAssign(router, batch.ID, map[string]string{"user_id": "learner-730-in"})

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "learner-730-in", assignedLicence(t, db, batch.ID).UserID)
}
