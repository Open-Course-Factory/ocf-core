package organizations_tests

// An organization's limits, plan, servers, Incus UI access and active flag are
// set by platform administrators. Its owner and managers edit the rest of it
// through the same PATCH /organizations/:id: the platform's fields in their
// body are dropped, the rest applies.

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

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	controller "soli/formations/src/entityManagement/routes"
	orgRegistration "soli/formations/src/organizations/entityRegistration"
	organizationHooks "soli/formations/src/organizations/hooks"
	"soli/formations/src/organizations/models"
)

const platformFieldsBody = `{"display_name":"Renamed","max_groups":9999,"max_members":9999,
	"allowed_backends":["backend-x"],"default_backend":"backend-x","incus_ui_enabled":true,"is_active":false}`

// patchOrganization serves the real generic PATCH /organizations/:id for actor.
func patchOrganization(t *testing.T, db *gorm.DB, orgID uuid.UUID, actor string, roles []string, body string) *httptest.ResponseRecorder {
	t.Helper()
	prev := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	orgRegistration.RegisterOrganization(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = prev })

	gc := controller.NewGenericController(db, nil)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", actor); c.Set("userRoles", roles); c.Next() })
	router.PATCH("/api/v1/organizations/:id", gc.EditEntity)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/organizations/"+orgID.String(), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	return rec
}

func loadOrganization(t *testing.T, db *gorm.DB, orgID uuid.UUID) models.Organization {
	t.Helper()
	var org models.Organization
	require.NoError(t, db.First(&org, "id = ?", orgID).Error)
	return org
}

func TestOrganizationPatch_OwnerOrManager_PlatformFieldsDroppedTheRestApplied(t *testing.T) {
	for _, actor := range []string{"owner-1", "manager-1"} {
		t.Run(actor, func(t *testing.T) {
			db, orgID := seedGenericWritesOrg(t)
			before := loadOrganization(t, db, orgID)

			rec := patchOrganization(t, db, orgID, actor, platformMember, platformFieldsBody)

			require.Less(t, rec.Code, 300, rec.Body.String())
			after := loadOrganization(t, db, orgID)
			assert.Equal(t, "Renamed", after.DisplayName, "the organization's own fields still apply")
			assert.Equal(t, before.MaxGroups, after.MaxGroups)
			assert.Equal(t, before.MaxMembers, after.MaxMembers)
			assert.Equal(t, before.AllowedBackends, after.AllowedBackends)
			assert.Equal(t, before.DefaultBackend, after.DefaultBackend)
			assert.Equal(t, before.IncusUIEnabled, after.IncusUIEnabled)
			assert.Equal(t, before.IsActive, after.IsActive)
		})
	}
}

func TestOrganizationPatch_PlatformAdministrator_SetsPlatformFields(t *testing.T) {
	db, orgID := seedGenericWritesOrg(t)

	rec := patchOrganization(t, db, orgID, "platform-admin", platformAdministrator, platformFieldsBody)

	require.Less(t, rec.Code, 300, rec.Body.String())
	after := loadOrganization(t, db, orgID)
	assert.Equal(t, 9999, after.MaxMembers)
	assert.Equal(t, 9999, after.MaxGroups)
	assert.Equal(t, []string{"backend-x"}, after.AllowedBackends)
	assert.Equal(t, "backend-x", after.DefaultBackend)
	assert.True(t, after.IncusUIEnabled)
	assert.False(t, after.IsActive)
}

// A member creating an organization gets the team limits, whatever the body asks.
func TestOrganizationCreate_Member_GetsTheTeamLimits(t *testing.T) {
	org := &models.Organization{Name: "mine", DisplayName: "Mine", MaxGroups: 9999, MaxMembers: 9999}

	err := organizationHooks.NewOrganizationAdminOnlyFieldsHook().Execute(&hooks.HookContext{
		EntityName: "Organization", HookType: hooks.BeforeCreate, NewEntity: org, UserID: "member-1", UserRoles: platformMember,
	})

	require.NoError(t, err)
	assert.Equal(t, models.DefaultTeamMaxGroups, org.MaxGroups)
	assert.Equal(t, models.DefaultTeamMaxMembers, org.MaxMembers)
}

// An organization's managers may require its learners' runs on the servers,
// and lift it again, through the organization PATCH.
func TestOrganizationPatch_Manager_SetsAndLiftsRequireServerRuns(t *testing.T) {
	db, orgID := seedGenericWritesOrg(t)

	rec := patchOrganization(t, db, orgID, "manager-1", platformMember, `{"require_server_runs": true}`)
	require.Less(t, rec.Code, 300, rec.Body.String())
	assert.True(t, loadOrganization(t, db, orgID).RequireServerRuns)

	rec = patchOrganization(t, db, orgID, "manager-1", platformMember, `{"require_server_runs": false}`)
	require.Less(t, rec.Code, 300, rec.Body.String())
	assert.False(t, loadOrganization(t, db, orgID).RequireServerRuns)
}
