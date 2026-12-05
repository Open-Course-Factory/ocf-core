package scenarios_test

// The generic /machine-templates routes as a Member uses them: who reads which
// template, who writes it. Production wiring: the real registration and the
// real template hooks.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	orgModels "soli/formations/src/organizations/models"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

func machineTemplateRouter(t *testing.T, db *gorm.DB, userID string, roles []string) *gin.Engine {
	t.Helper()
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterMachineTemplate(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	for _, hook := range scenarioHooks.NewMachineTemplateHooks(db) {
		_ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName()) // a second router in the same test
		require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(hook))
		name := hook.GetName()
		t.Cleanup(func() { _ = hooks.GlobalHookRegistry.UnregisterHook(name) })
	}
	mockEnforcer := authMocks.NewMockEnforcer()
	mockEnforcer.EnforceFunc = func(params ...any) (bool, error) { return true, nil }
	originalEnforcer := casdoor.Enforcer
	casdoor.Enforcer = mockEnforcer
	t.Cleanup(func() { casdoor.Enforcer = originalEnforcer })

	gen := entityManagementController.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
		c.Next()
	})
	api.GET("/machine-templates", gen.GetEntities)
	api.GET("/machine-templates/:id", gen.GetEntity)
	api.POST("/machine-templates", gen.AddEntity)
	api.PATCH("/machine-templates/:id", gen.EditEntity)
	api.DELETE("/machine-templates/:id", func(c *gin.Context) { gen.DeleteEntity(c, true) })
	return r
}

func callTemplates(t *testing.T, r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, reader)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func makeTemplate(t *testing.T, db *gorm.DB, name string, orgID *uuid.UUID, public bool) models.MachineTemplate {
	t.Helper()
	template := models.MachineTemplate{Name: name, Title: name, OrganizationID: orgID, IsPublic: public, InstanceType: "s",
		Kind: models.MachineKindServer, InstanceKind: models.InstanceKindContainer, SetupScript: "echo " + name}
	require.NoError(t, db.Create(&template).Error)
	return template
}

func listedTemplateNames(t *testing.T, r *gin.Engine) []string {
	t.Helper()
	w := callTemplates(t, r, http.MethodGet, "/machine-templates", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	names := []string{}
	for _, row := range page.Data {
		names = append(names, row.Name)
	}
	return names
}

func TestMachineTemplateRead_TeacherSeesTheirOrgsAndPublicOnes(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgA := seedTemplateAuthor(t, db, "teacher", false)
	_, orgB := seedTemplateAuthor(t, db, "teacher", false)
	makeTemplate(t, db, "org-a-router", &orgA, false)
	makeTemplate(t, db, "shared-debian", nil, true)
	other := makeTemplate(t, db, "org-b-secret", &orgB, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.ElementsMatch(t, []string{"org-a-router", "shared-debian"}, listedTemplateNames(t, r))
	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodGet, "/machine-templates/"+other.ID.String(), nil).Code,
		"a known id does not reveal another organization's template")
}

// A learner of the organization runs its labs; the setup scripts in its
// templates may hold the answers, so they read public templates only.
func TestMachineTemplateRead_LearnerSeesPublicOnesOnly(t *testing.T) {
	db := freshTestDB(t)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	exam := makeTemplate(t, db, "exam-machine", &orgID, false)
	makeTemplate(t, db, "shared-debian", nil, true)
	r := machineTemplateRouter(t, db, learner, []string{"member"})

	assert.ElementsMatch(t, []string{"shared-debian"}, listedTemplateNames(t, r))
	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodGet, "/machine-templates/"+exam.ID.String(), nil).Code)
}

func reloadTemplate(t *testing.T, db *gorm.DB, id uuid.UUID) models.MachineTemplate {
	t.Helper()
	var template models.MachineTemplate
	require.NoError(t, db.Unscoped().First(&template, "id = ?", id).Error)
	return template
}

func TestMachineTemplateEdit_AuthorWithPlan_Saved(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{
		"title": "Edge router", "kind": "router", "instance_kind": "vm",
		"ports": []map[string]any{{"name": "wan0", "role": "wan"}, {"name": "lan0", "role": "lan"}},
		"disks": []map[string]any{{"name": "raw", "size_gb": 4, "type": "block"}},
	})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	saved := reloadTemplate(t, db, template.ID)
	assert.Equal(t, "Edge router", saved.Title)
	assert.Equal(t, models.MachineKindRouter, saved.Kind)
	assert.Equal(t, models.InstanceKindVM, saved.InstanceKind)
	assert.Equal(t, []models.MachinePort{{Name: "wan0", Role: "wan"}, {Name: "lan0", Role: "lan"}}, saved.Ports)
	assert.Equal(t, []models.MachineDisk{{Name: "raw", SizeGB: 4, Type: "block"}}, saved.Disks)
	assert.Equal(t, "router", saved.Name, "fields the PATCH does not name are kept")
}

func TestMachineTemplateEdit_WithoutTheRightToAuthor_Forbidden(t *testing.T) {
	cases := []struct {
		name       string
		role       orgModels.OrganizationMemberRole
		planAllows bool
		switchOn   bool
	}{
		{"learner", "member", true, true},
		{"plan without templates", "teacher", false, true},
		{"switch off", "teacher", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := freshTestDB(t)
			switchMachineTemplates(t, db, tc.switchOn)
			userID, orgID := seedTemplateAuthor(t, db, tc.role, tc.planAllows)
			template := makeTemplate(t, db, "router", &orgID, false)
			r := machineTemplateRouter(t, db, userID, []string{"member"})

			assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"title": "x"}).Code)
			assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodDelete, "/machine-templates/"+template.ID.String(), nil).Code)
			assert.Equal(t, "router", reloadTemplate(t, db, template.ID).Title)
		})
	}
}

func TestMachineTemplateEdit_PlatformTemplateByATeacher_Forbidden(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, _ := seedTemplateAuthor(t, db, "owner", true)
	shared := makeTemplate(t, db, "shared-debian", nil, true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+shared.ID.String(), map[string]any{"title": "mine"}).Code)
}

func TestMachineTemplateEdit_TeacherMakingItPublic_Forbidden(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"is_public": true}).Code)
	assert.False(t, reloadTemplate(t, db, template.ID).IsPublic)

	admin := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})
	assert.Equal(t, http.StatusNoContent, callTemplates(t, admin, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"is_public": true}).Code)
	assert.True(t, reloadTemplate(t, db, template.ID).IsPublic)
}

func TestMachineTemplateEdit_FrozenTemplate_Conflict(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	require.NoError(t, db.Model(&template).Update("frozen_at", time.Now()).Error)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusConflict, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"title": "x"}).Code)
}

// The author picks container or VM: a block disk on a container is refused,
// never turned into a VM behind their back.
func TestMachineTemplateEdit_BlockDiskOnAContainer_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "storage", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{
		"disks": []map[string]any{{"name": "raw", "size_gb": 4, "type": "block"}},
	})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	saved := reloadTemplate(t, db, template.ID)
	assert.Empty(t, saved.Disks)
	assert.Equal(t, models.InstanceKindContainer, saved.InstanceKind)
}

func TestMachineTemplateDelete_UnusedTemplate_Deleted(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, "/machine-templates/"+template.ID.String(), nil).Code)
	assert.NotNil(t, reloadTemplate(t, db, template.ID).DeletedAt.Time)
	var live int64
	db.Model(&models.MachineTemplate{}).Where("id = ?", template.ID).Count(&live)
	assert.Zero(t, live)
}

func TestMachineTemplateDelete_TemplateALabRunsOn_Conflict(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusConflict, callTemplates(t, r, http.MethodDelete, "/machine-templates/"+lab.MachineTemplateID.String(), nil).Code)
}

func TestMachineTemplateCreate_AdministratorPlatformTemplate_AuthoredByThem(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	r := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})

	w := callTemplates(t, r, http.MethodPost, "/machine-templates", map[string]any{
		"name": "debian-base", "title": "Debian", "is_public": true, "instance_type": "s", "created_by_id": "someone-else",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var out struct {
		ID           uuid.UUID `json:"id"`
		Kind         string    `json:"kind"`
		InstanceKind string    `json:"instance_kind"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	saved := reloadTemplate(t, db, out.ID)
	assert.Equal(t, "admin-1", saved.CreatedByID)
	assert.True(t, saved.IsPublic)
	assert.Nil(t, saved.OrganizationID)
	assert.Equal(t, models.MachineKindServer, out.Kind)
	assert.Equal(t, models.InstanceKindContainer, out.InstanceKind)
}
