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
