package scenarios_test

// The machine template routes of their own: creating a template in an
// organization (also as a copy of another), and the usage the edit warning
// shows.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	ems "soli/formations/src/entityManagement/entityManagementService"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
)

func machineTemplateOrgRouter(t *testing.T, db *gorm.DB, userID string, roles []string) *gin.Engine {
	t.Helper()
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterMachineTemplate(ems.GlobalEntityRegistrationService) // its declared rules, as at boot
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	registerMachineTemplateHooks(t, db)
	controller := scenarioController.NewMachineTemplateController(db)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
		c.Next()
	})
	api.POST("/organizations/:id/machine-templates", controller.OrgCreate)
	api.GET("/machine-templates/:id/usage", controller.Usage)
	return r
}

func createdTemplate(t *testing.T, db *gorm.DB, body []byte) models.MachineTemplate {
	t.Helper()
	var out struct {
		ID uuid.UUID `json:"id"`
	}
	require.NoError(t, json.Unmarshal(body, &out))
	var template models.MachineTemplate
	require.NoError(t, db.Preload("CompatibleInstanceTypes").First(&template, "id = ?", out.ID).Error)
	return template
}

func TestMachineTemplateOrgCreate_Author_CreatedInThePathOrganization(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "edge-router", "title": "Edge router", "kind": "router", "instance_type": "s",
		"organization_id": uuid.New(), "created_by_id": "someone-else",
		"ports": []map[string]any{{"name": "wan0", "role": "wan"}},
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var out struct {
		CanManage bool `json:"can_manage"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.True(t, out.CanManage)
	saved := createdTemplate(t, db, w.Body.Bytes())
	require.NotNil(t, saved.OrganizationID)
	assert.Equal(t, orgID, *saved.OrganizationID, "the path names the organization, never the body")
	assert.Equal(t, teacher, saved.CreatedByID)
	assert.Equal(t, models.MachineKindRouter, saved.Kind)
	assert.Equal(t, models.InstanceKindContainer, saved.InstanceKind)
	assert.Equal(t, []models.MachinePort{{Name: "wan0", Role: "wan"}}, saved.Ports)
}

func TestMachineTemplateOrgCreate_PlanWithoutTemplates_Forbidden(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{"name": "x", "instance_type": "s"})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var count int64
	db.Model(&models.MachineTemplate{}).Count(&count)
	assert.Zero(t, count)
}

func TestMachineTemplateOrgCreate_InvalidShape_BadRequest(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "x", "instance_type": "s", "disks": []map[string]any{{"name": "raw", "size_gb": 2, "type": "block"}},
	})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// Copying is creating with copy_of: the body is the new template, the source
// lends its images. A frozen template is changed this way.
func TestMachineTemplateOrgCreate_CopyOfAReadableTemplate_TakesItsImages(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	require.NoError(t, db.Create(&models.ScenarioInstanceType{ScenarioID: lab.ID, MachineTemplateID: &lab.MainMachine().MachineTemplateID, InstanceType: "debian-13", Priority: 1}).Error)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "web-lab-v2", "instance_type": "m", "copy_of": lab.MainMachine().MachineTemplateID,
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	saved := createdTemplate(t, db, w.Body.Bytes())
	assert.Equal(t, "m", saved.InstanceType)
	require.Len(t, saved.CompatibleInstanceTypes, 1)
	assert.Equal(t, "debian-13", saved.CompatibleInstanceTypes[0].InstanceType)
	var source models.MachineTemplate
	require.NoError(t, db.Preload("CompatibleInstanceTypes").First(&source, "id = ?", lab.MainMachine().MachineTemplateID).Error)
	assert.Len(t, source.CompatibleInstanceTypes, 1, "the source keeps its own")
}

func TestMachineTemplateOrgCreate_CopyOfAnUnreadableTemplate_NotFound(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", true)
	secret := makeTemplate(t, db, "secret", &otherOrg, false)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "stolen", "instance_type": "s", "copy_of": secret.ID,
	})
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}

func TestMachineTemplateUsage_ListsTheLabsTheCallerSees(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	r := machineTemplateOrgRouter(t, db, f.teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+f.template.ID.String()+"/usage", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var usage scenarioHooks.MachineTemplateUsage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &usage))
	require.Len(t, usage.Labs, 1)
	assert.Equal(t, f.ownLab.ID, usage.Labs[0].ID)
	assert.Equal(t, 1, usage.OtherCount)
}

func TestMachineTemplateUsage_UnreadableTemplate_NotFound(t *testing.T) {
	db := freshTestDB(t)
	learner, orgID := seedTemplateAuthor(t, db, "member", true)
	template := makeTemplate(t, db, "exam", &orgID, false)
	r := machineTemplateOrgRouter(t, db, learner, []string{"member"})

	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodGet, "/machine-templates/"+template.ID.String()+"/usage", nil).Code)
}

// The template's distribution is its first image, as on a lab: a template
// made outside any lab carries it itself.
func TestMachineTemplateOrgCreate_WithItsDistribution_Saved(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "alpine-box", "instance_type": "xs",
		"compatible_instance_types": []map[string]any{{"instance_type": "alpine-3", "os_type": "apk", "priority": 0}},
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	saved := createdTemplate(t, db, w.Body.Bytes())
	require.Len(t, saved.CompatibleInstanceTypes, 1)
	assert.Equal(t, "alpine-3", saved.CompatibleInstanceTypes[0].InstanceType)
	assert.Equal(t, "apk", saved.CompatibleInstanceTypes[0].OsType)
}

// N3: an administrator reads every template, but a missing one is still missing.
func TestMachineTemplateUsage_AdministratorAndAMissingTemplate_NotFound(t *testing.T) {
	db := freshTestDB(t)
	r := machineTemplateOrgRouter(t, db, "admin-1", []string{"administrator"})

	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodGet, "/machine-templates/"+uuid.NewString()+"/usage", nil).Code)
}

func TestMachineTemplateOrgCreate_ImageTooLong_BadRequest(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateOrgRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPost, "/organizations/"+orgID.String()+"/machine-templates", map[string]any{
		"name": "box", "instance_type": "s",
		"compatible_instance_types": []map[string]any{{"instance_type": strings.Repeat("i", 256)}},
	})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}
