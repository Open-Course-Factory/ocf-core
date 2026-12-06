package organizations_tests

// An administrator puts an organization's extra-disk quota back to the
// platform default by sending -1: PATCH cannot carry a null.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ems "soli/formations/src/entityManagement/entityManagementService"
	controller "soli/formations/src/entityManagement/routes"
	orgRegistration "soli/formations/src/organizations/entityRegistration"
	"soli/formations/src/organizations/models"
)

func TestExtraDiskQuota_AdministratorSendsMinusOne_BackToThePlatformDefault(t *testing.T) {
	db, orgID := seedGenericWritesOrg(t)
	require.NoError(t, db.Model(&models.Organization{}).Where("id = ?", orgID).Update("extra_disk_quota_gb", 32).Error)
	prev := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	orgRegistration.RegisterOrganization(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = prev })
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", "platform-admin")
		c.Set("userRoles", platformAdministrator)
		c.Next()
	})
	router.PATCH("/api/v1/organizations/:id", controller.NewGenericController(db, nil).EditEntity)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/organizations/"+orgID.String(), strings.NewReader(`{"extra_disk_quota_gb":-1}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Less(t, rec.Code, 300, rec.Body.String())
	var org models.Organization
	require.NoError(t, db.First(&org, "id = ?", orgID).Error)
	assert.Nil(t, org.ExtraDiskQuotaGB, "-1 clears the organization's own figure")
}
