package payment_tests

// The real BillingAddress registration, wired as main.go wires it, driven
// through the real generic handlers: its declared owner rules decide.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementModels "soli/formations/src/entityManagement/models"
	controller "soli/formations/src/entityManagement/routes"
	registration "soli/formations/src/payment/entityRegistration"
	paymentHooks "soli/formations/src/payment/hooks"
	"soli/formations/src/payment/models"
)

// createTestBillingAddress inserts a BillingAddress owned by the given userID
func createTestBillingAddress(t *testing.T, userID string) *models.BillingAddress {
	t.Helper()
	address := &models.BillingAddress{
		BaseModel:  entityManagementModels.BaseModel{ID: uuid.New()},
		UserID:     userID,
		Line1:      "123 Main St",
		City:       "Paris",
		PostalCode: "75001",
		Country:    "FR",
	}
	require.NoError(t, sharedTestDB.Create(address).Error)
	return address
}

// wireRealBillingAddress registers the real BillingAddress in a fresh
// registry with its hooks, and restores the globals when the test ends.
func wireRealBillingAddress(t *testing.T) *gorm.DB {
	t.Helper()
	db := freshTestDB(t)
	prev := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	hooks.GlobalHookRegistry.ClearAllHooks()
	hooks.GlobalHookRegistry.DisableAllHooks(false)
	t.Cleanup(func() {
		ems.GlobalEntityRegistrationService = prev
		hooks.GlobalHookRegistry.ClearAllHooks()
		access.RouteRegistry.Reset()
	})
	registration.RegisterBillingAddress(ems.GlobalEntityRegistrationService)
	require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(paymentHooks.NewBillingAddressValidationHook(db)))
	ems.RegisterOwnershipHooks(db)
	return db
}

func billingAddressRouter(db *gorm.DB, userID string, roles ...string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	gc := controller.NewGenericController(db, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
	})
	r.POST("/api/v1/billing-addresses", gc.AddEntity)
	r.PATCH("/api/v1/billing-addresses/:id", gc.EditEntity)
	r.DELETE("/api/v1/billing-addresses/:id", func(c *gin.Context) { gc.DeleteEntity(c, true) })
	return r
}

func sendBillingAddress(r *gin.Engine, method, path, body string) int {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func reloadBillingAddress(t *testing.T, db *gorm.DB, id uuid.UUID) (models.BillingAddress, bool) {
	t.Helper()
	var got models.BillingAddress
	err := db.First(&got, "id = ?", id).Error
	return got, err == nil
}

func TestBillingAddressAccess_NonOwnerAndAnonymous_CannotWrite(t *testing.T) {
	db := wireRealBillingAddress(t)
	theirs := createTestBillingAddress(t, "user-B")
	path := "/api/v1/billing-addresses/" + theirs.ID.String()

	for _, caller := range []*gin.Engine{billingAddressRouter(db, "user-A", "member"), billingAddressRouter(db, "")} {
		assert.Equal(t, http.StatusForbidden, sendBillingAddress(caller, "PATCH", path, `{"line1":"hijacked"}`))
		assert.Equal(t, http.StatusForbidden, sendBillingAddress(caller, "DELETE", path, ""))
	}
	got, kept := reloadBillingAddress(t, db, theirs.ID)
	require.True(t, kept)
	assert.Equal(t, "123 Main St", got.Line1)
}

func TestBillingAddressAccess_OwnerAndAdministrator_MayWrite(t *testing.T) {
	db := wireRealBillingAddress(t)
	mine := createTestBillingAddress(t, "user-A")
	theirs := createTestBillingAddress(t, "user-B")

	owner := billingAddressRouter(db, "user-A", "member")
	assert.Equal(t, http.StatusNoContent, sendBillingAddress(owner, "PATCH", "/api/v1/billing-addresses/"+mine.ID.String(), `{"line1":"moved"}`))
	got, _ := reloadBillingAddress(t, db, mine.ID)
	assert.Equal(t, "moved", got.Line1)
	assert.Equal(t, "user-A", got.UserID)

	admin := billingAddressRouter(db, "admin-1", "administrator")
	assert.Equal(t, http.StatusNoContent, sendBillingAddress(admin, "DELETE", "/api/v1/billing-addresses/"+theirs.ID.String(), ""))
	_, kept := reloadBillingAddress(t, db, theirs.ID)
	assert.False(t, kept)
}

func TestBillingAddressAccess_MemberCreate_IsOwnedByTheCaller(t *testing.T) {
	db := wireRealBillingAddress(t)
	member := billingAddressRouter(db, "user-A", "member")

	require.Equal(t, http.StatusCreated, sendBillingAddress(member, "POST", "/api/v1/billing-addresses",
		`{"line1":"2 rue","city":"Lyon","postal_code":"69001","country":"FR","user_id":"user-B"}`))

	var created models.BillingAddress
	require.NoError(t, db.Where("line1 = ?", "2 rue").First(&created).Error)
	assert.Equal(t, "user-A", created.UserID)
}
