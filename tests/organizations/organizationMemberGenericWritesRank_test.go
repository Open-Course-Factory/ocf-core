// tests/organizations/organizationMemberGenericWritesRank_test.go
//
// The generic organization-member PATCH and DELETE follow the rank rule of
// offboarding and reinstating: a caller acts only on a member they outrank (the
// owner on anyone but a platform administrator, a manager on plain members).
// is_active belongs to offboard / reinstate, and an offboarded row belongs to
// its offboarding: reinstate or erase are the ways out, not a generic delete.
package organizations_tests

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	controller "soli/formations/src/entityManagement/routes"
	orgRegistration "soli/formations/src/organizations/entityRegistration"
	"soli/formations/src/organizations/models"
	"soli/formations/src/organizations/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedGenericWritesOrg seeds owner-1 (owner), manager-1 and manager-2
// (managers), teacher-1 (teacher), student-1 (member) and admin-1 (a member who
// is a platform administrator), with the real organization hooks registered.
func seedGenericWritesOrg(t *testing.T) (*gorm.DB, uuid.UUID) {
	t.Helper()
	installMockEnforcer(t).GetRolesForUserFunc = adminRoleFor("admin-1")
	db := newOrgRoleCapDB(t)
	orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{
		"owner-1":   models.OrgRoleOwner,
		"manager-1": models.OrgRoleManager,
		"manager-2": models.OrgRoleManager,
		"teacher-1": models.OrganizationMemberRole(access.RoleTeacher),
		"student-1": models.OrgRoleMember,
		"admin-1":   models.OrgRoleMember,
	})
	registerOrgHooks(t, db, nil)
	return db, orgID
}

func markOffboarded(t *testing.T, db *gorm.DB, orgID uuid.UUID, userID string) {
	t.Helper()
	now := time.Now()
	require.NoError(t, db.Model(&models.OrganizationMember{}).
		Where("organization_id = ? AND user_id = ?", orgID, userID).
		Updates(map[string]any{"is_active": false, "left_at": now, "scheduled_erasure_at": now.AddDate(0, 0, 10)}).Error)
}

// genericPatch runs body through the generic PATCH path: decoded and mapped by
// the real registration, authorized by the real BeforeUpdate hooks against the
// stored row, then written when authorized. Returns the hook error.
func genericPatch(t *testing.T, db *gorm.DB, orgID uuid.UUID, actor, target string, body map[string]any) error {
	t.Helper()
	svc := ems.NewEntityRegistrationService()
	orgRegistration.RegisterOrganizationMember(svc)
	ops, ok := svc.GetEntityOps("OrganizationMember")
	require.True(t, ok)
	edit := ops.NewEditDto()
	require.NoError(t, mapstructure.Decode(body, &edit))
	updates, err := ops.ConvertEditDtoToMap(edit)
	require.NoError(t, err)

	current := loadMember(t, db, orgID, target)
	err = hooks.GlobalHookRegistry.ExecuteHooks(&hooks.HookContext{
		EntityName: "OrganizationMember",
		HookType:   hooks.BeforeUpdate,
		EntityID:   current.ID,
		OldEntity:  &current,
		NewEntity:  updates,
		UserID:     actor,
		UserRoles:  platformMember,
	})
	delete(updates, "metadata") // SQLite cannot bind the jsonb map; no test reads it back
	if err == nil && len(updates) > 0 {
		require.NoError(t, db.Model(&models.OrganizationMember{}).Where("id = ?", current.ID).Updates(updates).Error)
	}
	return err
}

// genericDelete runs the real BeforeDelete hooks on the stored row, as the
// generic DELETE does. Returns the hook error.
func genericDelete(t *testing.T, db *gorm.DB, orgID uuid.UUID, actor string, actorRoles []string, target string) error {
	t.Helper()
	current := loadMember(t, db, orgID, target)
	return hooks.GlobalHookRegistry.ExecuteHooks(&hooks.HookContext{
		EntityName: "OrganizationMember",
		HookType:   hooks.BeforeDelete,
		EntityID:   current.ID,
		NewEntity:  &current,
		UserID:     actor,
		UserRoles:  actorRoles,
	})
}

func TestOrgMemberGenericPatch_IsActive_NeitherReactivatesNorDeactivates(t *testing.T) {
	for _, actor := range []string{"manager-1", "owner-1"} {
		t.Run(actor, func(t *testing.T) {
			db, orgID := seedGenericWritesOrg(t)
			markOffboarded(t, db, orgID, "student-1")

			_ = genericPatch(t, db, orgID, actor, "student-1", map[string]any{"is_active": true})
			_ = genericPatch(t, db, orgID, actor, "admin-1", map[string]any{"is_active": false})

			offboarded := loadMember(t, db, orgID, "student-1")
			assert.False(t, offboarded.IsActive, "only reinstate brings an offboarded member back")
			assert.NotNil(t, offboarded.LeftAt)
			assert.True(t, loadMember(t, db, orgID, "admin-1").IsActive, "only offboard deactivates a member")
		})
	}
}

func TestOrgMemberGenericPatch_RoleChange_FollowsTheRankRule(t *testing.T) {
	for _, c := range []struct {
		name, actor, target string
		role                models.OrganizationMemberRole
		allowed             bool
	}{
		{"manager demotes a peer manager", "manager-1", "manager-2", models.OrgRoleMember, false},
		{"manager promotes a member who is a platform administrator", "manager-1", "admin-1", models.OrgRoleManager, false},
		{"owner demotes a manager", "owner-1", "manager-2", models.OrgRoleMember, true},
		{"manager promotes a plain member", "manager-1", "student-1", models.OrgRoleManager, true},
		{"manager demotes a teacher", "manager-1", "teacher-1", models.OrgRoleMember, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, orgID := seedGenericWritesOrg(t)
			before := loadMember(t, db, orgID, c.target).Role

			err := genericPatch(t, db, orgID, c.actor, c.target, map[string]any{"role": string(c.role)})

			if c.allowed {
				require.NoError(t, err)
				assert.Equal(t, c.role, loadMember(t, db, orgID, c.target).Role)
				return
			}
			require.Error(t, err)
			assert.Equal(t, before, loadMember(t, db, orgID, c.target).Role)
		})
	}
}

// A patch without a role still writes the member: the caller must outrank them.
func TestOrgMemberGenericPatch_MetadataOnly_FollowsTheRankRule(t *testing.T) {
	db, orgID := seedGenericWritesOrg(t)
	body := map[string]any{"metadata": map[string]any{"note": "x"}}

	assert.Error(t, genericPatch(t, db, orgID, "manager-1", "manager-2", body), "a peer manager is out of reach")
	assert.Error(t, genericPatch(t, db, orgID, "manager-1", "admin-1", body), "a platform administrator is out of reach")
}

func TestOrgMemberGenericDelete_FollowsTheRankRule(t *testing.T) {
	for _, c := range []struct {
		name, actor, target string
		allowed             bool
	}{
		{"manager removes a peer manager", "manager-1", "manager-2", false},
		{"manager removes a member who is a platform administrator", "manager-1", "admin-1", false},
		{"owner removes a manager", "owner-1", "manager-2", true},
		{"manager removes a plain member", "manager-1", "student-1", true},
		{"manager removes a teacher", "manager-1", "teacher-1", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, orgID := seedGenericWritesOrg(t)

			err := genericDelete(t, db, orgID, c.actor, platformMember, c.target)

			if c.allowed {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestOrgMemberGenericDelete_OffboardedRow_Refused(t *testing.T) {
	for _, c := range []struct {
		actor string
		roles []string
	}{
		{"owner-1", platformMember},
		{"platform-admin", platformAdministrator},
	} {
		t.Run(c.actor, func(t *testing.T) {
			db, orgID := seedGenericWritesOrg(t)
			markOffboarded(t, db, orgID, "student-1")

			err := genericDelete(t, db, orgID, c.actor, c.roles, "student-1")

			assert.Error(t, err, "the offboarding owns this row: reinstate or erase it")
		})
	}
}

// genericMemberRoute serves the real generic PATCH and DELETE of
// /organization-members for actor, over the real registration and hooks.
func genericMemberRoute(t *testing.T, db *gorm.DB, actor string, roles []string) func(method, target string, body string) *httptest.ResponseRecorder {
	t.Helper()
	prev := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	orgRegistration.RegisterOrganizationMember(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = prev })

	gc := controller.NewGenericController(db, nil)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", actor); c.Set("userRoles", roles); c.Next() })
	router.PATCH("/api/v1/organization-members/:id", gc.EditEntity)
	router.DELETE("/api/v1/organization-members/:id", func(c *gin.Context) { gc.DeleteEntity(c, true) })
	return func(method, target, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/v1/organization-members/"+target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}
}

func memberRowID(t *testing.T, db *gorm.DB, orgID uuid.UUID, userID string) string {
	t.Helper()
	return loadMember(t, db, orgID, userID).ID.String()
}

// A body carrying only is_active is accepted and changes nothing: the field is
// no longer part of the edit DTO (ocf-front never sends it).
func TestOrgMemberGenericPatchRoute_OnlyIsActive_NoContentAndRowUnchanged(t *testing.T) {
	db, orgID := seedGenericWritesOrg(t)
	markOffboarded(t, db, orgID, "student-1")
	patch := genericMemberRoute(t, db, "manager-1", platformMember)

	// An offboarded row refuses any patch (see ..._OffboardedRow_Conflict); it stays offboarded.
	rec := patch(http.MethodPatch, memberRowID(t, db, orgID, "student-1"), `{"is_active":true}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.False(t, loadMember(t, db, orgID, "student-1").IsActive)
	assert.NotNil(t, loadMember(t, db, orgID, "student-1").LeftAt)

	seedMember(t, db, orgID, "student-2", models.OrgRoleMember)
	rec = patch(http.MethodPatch, memberRowID(t, db, orgID, "student-2"), `{"is_active":false}`)
	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.True(t, loadMember(t, db, orgID, "student-2").IsActive)
}

func TestOrgMemberGenericRoutes_ActorKinds_StatusAndRow(t *testing.T) {
	for _, c := range []struct {
		name, actor    string
		roles          []string
		method, target string
		body           string
		offboard       bool
		status         int
		rowStays       bool
	}{
		// A caller who may not read the row is answered as for a missing id.
		{"actor holds no membership: patch", "stranger", platformMember, http.MethodPatch, "student-1", `{"role":"manager"}`, false, http.StatusNotFound, true},
		{"actor holds no membership: delete", "stranger", platformMember, http.MethodDelete, "student-1", ``, false, http.StatusNotFound, true},
		{"manager patches own metadata", "manager-1", platformMember, http.MethodPatch, "manager-1", `{"metadata":{"a":"b"}}`, false, http.StatusForbidden, true},
		{"manager demotes self", "manager-1", platformMember, http.MethodPatch, "manager-1", `{"role":"member"}`, false, http.StatusForbidden, true},
		{"manager removes self", "manager-1", platformMember, http.MethodDelete, "manager-1", ``, false, http.StatusForbidden, true},
		{"plain member removes self", "student-1", platformMember, http.MethodDelete, "student-1", ``, false, http.StatusForbidden, true},
		{"manager demotes a teacher", "manager-1", platformMember, http.MethodPatch, "teacher-1", `{"role":"member"}`, false, http.StatusNoContent, true},
		{"manager removes a teacher", "manager-1", platformMember, http.MethodDelete, "teacher-1", ``, false, http.StatusNoContent, false},
		{"teacher patches a plain member", "teacher-1", platformMember, http.MethodPatch, "student-1", `{"metadata":{"a":"b"}}`, false, http.StatusForbidden, true},
		{"teacher removes a plain member", "teacher-1", platformMember, http.MethodDelete, "student-1", ``, false, http.StatusForbidden, true},
		{"non-manager removes an offboarded member, a row they may not read", "teacher-1", platformMember, http.MethodDelete, "student-1", ``, true, http.StatusNotFound, true},
		{"platform administrator demotes a manager", "platform-admin", platformAdministrator, http.MethodPatch, "manager-2", `{"role":"member"}`, false, http.StatusNoContent, true},
		{"platform administrator promotes a platform administrator member", "platform-admin", platformAdministrator, http.MethodPatch, "admin-1", `{"role":"manager"}`, false, http.StatusNoContent, true},
		{"platform administrator removes a manager", "platform-admin", platformAdministrator, http.MethodDelete, "manager-2", ``, false, http.StatusNoContent, false},
		{"platform administrator removes an offboarded member", "platform-admin", platformAdministrator, http.MethodDelete, "student-1", ``, true, http.StatusConflict, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, orgID := seedGenericWritesOrg(t)
			if c.offboard {
				markOffboarded(t, db, orgID, c.target)
			}

			rec := genericMemberRoute(t, db, c.actor, c.roles)(c.method, memberRowID(t, db, orgID, c.target), c.body)

			assert.Equal(t, c.status, rec.Code, rec.Body.String())
			want := int64(0)
			if c.rowStays {
				want = 1
			}
			assert.Equal(t, want, countMemberRows(t, db, orgID, c.target))
		})
	}
}

// An offboarded row belongs to its offboarding: a patch is refused like a
// delete, for everyone who passes the manage check, so a departed account
// gains no role (and no manager grant from the AfterUpdate hook).
func TestOrgMemberGenericPatchRoute_OffboardedRow_Conflict(t *testing.T) {
	for _, c := range []struct {
		name, actor string
		roles       []string
		body        string
		status      int
	}{
		{"manager promotes to manager", "manager-1", platformMember, `{"role":"manager"}`, http.StatusConflict},
		{"manager patches metadata", "manager-1", platformMember, `{"metadata":{"a":"b"}}`, http.StatusConflict},
		{"owner promotes to manager", "owner-1", platformMember, `{"role":"manager"}`, http.StatusConflict},
		{"platform administrator promotes to manager", "platform-admin", platformAdministrator, `{"role":"manager"}`, http.StatusConflict},
		{"non-manager, who may not read the offboarded row, is answered as for a missing row", "teacher-1", platformMember, `{"role":"manager"}`, http.StatusNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, orgID := seedGenericWritesOrg(t)
			markOffboarded(t, db, orgID, "student-1")

			rec := genericMemberRoute(t, db, c.actor, c.roles)(http.MethodPatch, memberRowID(t, db, orgID, "student-1"), c.body)

			assert.Equal(t, c.status, rec.Code, rec.Body.String())
			assert.Equal(t, models.OrgRoleMember, loadMember(t, db, orgID, "student-1").Role)
		})
	}
}

// The narrow reach (offboard, reinstate, import, password regeneration) is the
// owner's, or an active manager's on plain members: holding just any row is not enough.
func TestCheckActorOutranksMember_NarrowReach_OnlyActiveManagersAndOwner(t *testing.T) {
	for _, c := range []struct {
		name, actor string
		role        models.OrganizationMemberRole
		inactive    bool
		reaches     bool
	}{
		{"plain member", "actor-member", models.OrgRoleMember, false, false},
		{"teacher", "actor-teacher", models.OrganizationMemberRole(access.RoleTeacher), false, false},
		{"unknown role", "actor-unknown", "not-a-role", false, false},
		{"inactive manager", "actor-inactive-manager", models.OrgRoleManager, true, false},
		{"manager", "actor-manager", models.OrgRoleManager, false, true},
		{"owner", "owner-1", models.OrgRoleOwner, false, true},
		{"owner whose row is inactive (owner_user_id alone)", "owner-1", models.OrgRoleOwner, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			installMockEnforcer(t)
			db := newOrgRoleCapDB(t)
			orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{
				"owner-1": models.OrgRoleOwner, c.actor: c.role, "target-member": models.OrgRoleMember,
			})
			if c.inactive {
				require.NoError(t, db.Model(&models.OrganizationMember{}).
					Where("organization_id = ? AND user_id = ?", orgID, c.actor).Update("is_active", false).Error)
			}
			var org models.Organization
			require.NoError(t, db.First(&org, "id = ?", orgID).Error)

			err := services.CheckActorOutranksMember(db, &org, c.actor, false, "target-member", services.ReachPlainMembers)

			if c.reaches {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, services.ErrOutranksCaller)
			}
		})
	}
}

// A second active owner row is not the recorded owner: it keeps the rank rule
// and reaches neither the recorded owner nor, under the narrow reach, a manager.
func TestCheckActorOutranksMember_SecondOwnerRow_DoesNotReachTheRecordedOwner(t *testing.T) {
	for _, reach := range []services.MemberReach{services.ReachPlainMembers, services.ReachLowerRoles} {
		installMockEnforcer(t)
		db := newOrgRoleCapDB(t)
		orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{
			"owner-1": models.OrgRoleOwner, "second-owner": models.OrgRoleOwner, "manager-1": models.OrgRoleManager,
		})
		var org models.Organization
		require.NoError(t, db.First(&org, "id = ?", orgID).Error)

		assert.ErrorIs(t, services.CheckActorOutranksMember(db, &org, "second-owner", false, "owner-1", reach), services.ErrOutranksCaller, "reach %d", reach)
		if reach == services.ReachPlainMembers {
			assert.ErrorIs(t, services.CheckActorOutranksMember(db, &org, "second-owner", false, "manager-1", reach), services.ErrOutranksCaller)
		}
	}
}

// Under the wide reach (generic member PATCH and DELETE) too, an inactive row grants nothing.
func TestCheckActorOutranksMember_WideReach_InactiveManagerReachesNoOne(t *testing.T) {
	for _, inactive := range []bool{false, true} {
		installMockEnforcer(t)
		db := newOrgRoleCapDB(t)
		orgID := seedOrgWithMembers(t, db, "owner-1", map[string]models.OrganizationMemberRole{
			"owner-1": models.OrgRoleOwner, "actor-manager": models.OrgRoleManager, "target-member": models.OrgRoleMember,
		})
		if inactive {
			require.NoError(t, db.Model(&models.OrganizationMember{}).
				Where("organization_id = ? AND user_id = ?", orgID, "actor-manager").Update("is_active", false).Error)
		}
		var org models.Organization
		require.NoError(t, db.First(&org, "id = ?", orgID).Error)

		err := services.CheckActorOutranksMember(db, &org, "actor-manager", false, "target-member", services.ReachLowerRoles)

		if inactive {
			assert.ErrorIs(t, err, services.ErrOutranksCaller, "an inactive manager")
		} else {
			assert.NoError(t, err, "an active manager")
		}
	}
}
