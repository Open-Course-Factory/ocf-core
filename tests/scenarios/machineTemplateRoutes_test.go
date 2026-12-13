package scenarios_test

// The generic /machine-templates routes as a Member uses them: who reads which
// template, who writes it. Production wiring: the real registration and the
// real template hooks.

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	orgModels "soli/formations/src/organizations/models"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
)

func machineTemplateRouter(t *testing.T, db *gorm.DB, userID string, roles []string) *gin.Engine {
	t.Helper()
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterMachineTemplate(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	registerMachineTemplateHooks(t, db)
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
	api.POST("/organizations/:id/machine-templates", scenarioController.NewMachineTemplateController(db).OrgCreate)
	api.PATCH("/machine-templates/:id", gen.EditEntity)
	api.DELETE("/machine-templates/:id", func(c *gin.Context) { gen.DeleteEntity(c, true) })
	return r
}

// registerMachineTemplateHooks registers the production template hooks for
// the test, replacing those a previous router of the same test registered.
// registerMachineTemplateHooks registers the template's business hooks and
// the rule hook its declared Access generates, as the boot does
// (ems.RegisterOwnershipHooks), on db.
func registerMachineTemplateHooks(t *testing.T, db *gorm.DB) {
	t.Helper()
	declaring := ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterMachineTemplate(declaring)
	ruleHook := hooks.NewRuleHook("MachineTemplate", *declaring.GetDeclaredAccess("MachineTemplate"))
	// The rule hook and the generic read's computed fields read the database
	// through sqldb.DB.
	originalDB := sqldb.DB
	sqldb.DB = db
	t.Cleanup(func() { sqldb.DB = originalDB })
	for _, hook := range append(scenarioHooks.NewMachineTemplateHooks(db), ruleHook) {
		_ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName())
		require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(hook))
		name := hook.GetName()
		t.Cleanup(func() { _ = hooks.GlobalHookRegistry.UnregisterHook(name) })
	}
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

// A learner of the organization runs its labs; the setup scripts of the
// templates they run on may hold the answers, so they read public templates
// only, and those without their script or builds.
func TestMachineTemplateRead_LearnerSeesPublicOnesOnlyWithoutScripts(t *testing.T) {
	db := freshTestDB(t)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	exam := makeTemplate(t, db, "exam-machine", &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	r := machineTemplateRouter(t, db, learner, []string{"member"})

	assert.ElementsMatch(t, []string{"shared-debian"}, listedTemplateNames(t, r))
	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodGet, "/machine-templates/"+exam.ID.String(), nil).Code)
	for _, path := range []string{"/machine-templates", "/machine-templates/" + public.ID.String()} {
		w := callTemplates(t, r, http.MethodGet, path, nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.NotContains(t, w.Body.String(), "setup_script")
		assert.NotContains(t, w.Body.String(), "echo shared-debian", "the script's text, under any key")
	}
}

// A public template is copied by every organization's authors, so they read
// its script, whichever organization it came from.
func TestMachineTemplateRead_TeacherKeepsTheScripts(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", false)
	template := makeTemplate(t, db, "org-router", &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	theirsPublished := makeTemplate(t, db, "their-published", &otherOrg, true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	for _, id := range []uuid.UUID{template.ID, public.ID, theirsPublished.ID} {
		w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+id.String(), nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"setup_script":"echo `)
	}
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
		status     int
	}{
		{"learner, who cannot even read it", "member", true, true, http.StatusNotFound},
		{"plan without templates", "teacher", false, true, http.StatusForbidden},
		{"switch off", "teacher", true, false, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := freshTestDB(t)
			switchMachineTemplates(t, db, tc.switchOn)
			userID, orgID := seedTemplateAuthor(t, db, tc.role, tc.planAllows)
			template := makeTemplate(t, db, "router", &orgID, false)
			r := machineTemplateRouter(t, db, userID, []string{"member"})

			assert.Equal(t, tc.status, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"title": "x"}).Code)
			assert.Equal(t, tc.status, callTemplates(t, r, http.MethodDelete, "/machine-templates/"+template.ID.String(), nil).Code)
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

	assert.Equal(t, http.StatusConflict, callTemplates(t, r, http.MethodDelete, "/machine-templates/"+lab.MainMachine().MachineTemplateID.String(), nil).Code)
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

// pointLabAt makes lab's main machine run on the template, as a lab sharing
// it does.
func pointLabAt(t *testing.T, db *gorm.DB, lab *models.Scenario, templateID uuid.UUID) {
	t.Helper()
	require.NoError(t, db.Model(&models.ScenarioMachine{}).Where("id = ?", lab.MainMachine().ID).Update("machine_template_id", templateID).Error)
	lab.MainMachine().MachineTemplateID = templateID
	lab.MainMachine().MachineTemplate = nil
}

type templateInUse struct {
	teacher            string
	template           models.MachineTemplate
	ownLab, foreignLab *models.Scenario
}

// sharedTemplateInUse is a template of the teacher's organization that one of
// their labs and one lab of another organization run on.
func sharedTemplateInUse(t *testing.T, db *gorm.DB) templateInUse {
	t.Helper()
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	ownLab := makeScenario(t, db, "own-lab", teacher, &orgID, false)
	foreignLab := makeScenario(t, db, "foreign-lab", "someone", &otherOrg, false)
	pointLabAt(t, db, ownLab, template.ID)
	pointLabAt(t, db, foreignLab, template.ID)
	return templateInUse{teacher: teacher, template: template, ownLab: ownLab, foreignLab: foreignLab}
}

func TestMachineTemplateEdit_InUseWithoutMode_ConflictListsTheLabs(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	r := machineTemplateRouter(t, db, f.teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2"})
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	var body struct {
		Error struct {
			Details struct {
				Labs []struct {
					ID   uuid.UUID `json:"id"`
					Name string    `json:"name"`
				} `json:"labs"`
				OtherCount int `json:"other_count"`
			} `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Error.Details.Labs, 1, "only the labs the editor can see are named")
	assert.Equal(t, f.ownLab.ID, body.Error.Details.Labs[0].ID)
	assert.Equal(t, 1, body.Error.Details.OtherCount)
	assert.Equal(t, "echo router", reloadTemplate(t, db, f.template.ID).SetupScript)
}

// Changing a machine under every lab changes other trainers' classes: the
// organization's managers decide that, or an administrator.
func TestMachineTemplateEdit_InUseModeAll_ByAManager_EditsUnderEveryLab(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	manager := seedTemplateAuthorIn(t, db, *f.template.OrganizationID, "manager", true)
	r := machineTemplateRouter(t, db, manager, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2", "mode": "all"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, "echo v2", reloadTemplate(t, db, f.template.ID).SetupScript)
}

func TestMachineTemplateEdit_InUseModeAll_ByATeacher_Forbidden(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	r := machineTemplateRouter(t, db, f.teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2", "mode": "all"})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "echo router", reloadTemplate(t, db, f.template.ID).SetupScript)
}

func TestMachineTemplateRead_CanApplyToAll_ManagersOnly(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	manager := seedTemplateAuthorIn(t, db, *f.template.OrganizationID, "manager", true)
	canApplyToAll := func(userID string) bool {
		w := callTemplates(t, machineTemplateRouter(t, db, userID, []string{"member"}), http.MethodGet, "/machine-templates/"+f.template.ID.String(), nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var out struct {
			CanManage     bool `json:"can_manage"`
			CanApplyToAll bool `json:"can_apply_to_all"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.True(t, out.CanManage)
		return out.CanApplyToAll
	}

	assert.False(t, canApplyToAll(f.teacher))
	assert.True(t, canApplyToAll(manager))
}

func TestMachineTemplateEdit_UnknownMode_Refused(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	r := machineTemplateRouter(t, db, f.teacher, []string{"member"})

	assert.Equal(t, http.StatusBadRequest, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "x", "mode": "sometimes"}).Code)
}

// Freeze keeps the version every lab ran on, for those labs, in every
// organization, and edits the template for the labs to come.
func TestMachineTemplateEdit_InUseModeFreeze_LabsKeepTheOldVersion(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	require.NoError(t, db.Create(&models.ScenarioInstanceType{ScenarioID: f.ownLab.ID, MachineTemplateID: &f.template.ID, InstanceType: "debian-13", Priority: 1}).Error)
	r := machineTemplateRouter(t, db, f.teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2", "mode": "freeze"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	assert.Equal(t, "echo v2", reloadTemplate(t, db, f.template.ID).SetupScript)
	for _, lab := range []*models.Scenario{f.ownLab, f.foreignLab} {
		var reloaded models.Scenario
		require.NoError(t, db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").First(&reloaded, "id = ?", lab.ID).Error)
		frozen := reloaded.MainTemplate()
		require.NotNil(t, frozen)
		assert.NotEqual(t, f.template.ID, frozen.ID, "%s runs on the frozen copy", lab.Name)
		assert.Equal(t, "echo router", frozen.SetupScript)
		assert.NotNil(t, frozen.FrozenAt)
		assert.Contains(t, frozen.Name, "router-")
		assert.Equal(t, f.template.OrganizationID, frozen.OrganizationID)
		assert.False(t, frozen.IsPublic, "a private template's frozen copy stays private")
		require.Len(t, frozen.CompatibleInstanceTypes, 1, "the images stay with the version the labs ran on")
		assert.Equal(t, "debian-13", frozen.CompatibleInstanceTypes[0].InstanceType)
	}
	var copies int64
	db.Model(&models.MachineTemplate{}).Where("frozen_at IS NOT NULL").Count(&copies)
	assert.Equal(t, int64(1), copies, "one frozen copy for every lab")
}

func TestMachineTemplateEdit_UnusedTemplateWithAMode_Saved(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"title": "x", "mode": "freeze"}).Code)
	var copies int64
	db.Model(&models.MachineTemplate{}).Where("frozen_at IS NOT NULL").Count(&copies)
	assert.Zero(t, copies, "nothing to freeze for")
}

// can_manage is the authoring check for each template: the front shows edit
// and delete exactly where the write would pass.
func TestMachineTemplateRead_CanManageIsTheAuthoringCheck(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	own := makeTemplate(t, db, "org-router", &orgID, false)
	makeTemplate(t, db, "shared-debian", nil, true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodGet, "/machine-templates", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []struct {
			Name      string `json:"name"`
			CanManage bool   `json:"can_manage"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	manage := map[string]bool{}
	for _, row := range page.Data {
		manage[row.Name] = row.CanManage
	}
	assert.Equal(t, map[string]bool{"org-router": true, "shared-debian": false}, manage)

	var one struct {
		CanManage bool `json:"can_manage"`
	}
	w = callTemplates(t, r, http.MethodGet, "/machine-templates/"+own.ID.String(), nil)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &one))
	assert.True(t, one.CanManage)
}

func templateImages(t *testing.T, db *gorm.DB, templateID uuid.UUID) []string {
	t.Helper()
	var names []string
	require.NoError(t, db.Model(&models.ScenarioInstanceType{}).Where("machine_template_id = ?", templateID).Order("priority").Pluck("instance_type", &names).Error)
	return names
}

func TestMachineTemplateEdit_NewDistribution_ReplacesTheImages(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "box", &orgID, false)
	require.NoError(t, db.Create(&models.ScenarioInstanceType{MachineTemplateID: &template.ID, InstanceType: "debian-12"}).Error)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{
		"compatible_instance_types": []map[string]any{{"instance_type": "alpine-3", "os_type": "apk", "priority": 0}},
	})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, []string{"alpine-3"}, templateImages(t, db, template.ID))
}

func TestMachineTemplateEdit_FreezeWithANewDistribution_LabsKeepTheOldOne(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	require.NoError(t, db.Create(&models.ScenarioInstanceType{MachineTemplateID: &f.template.ID, InstanceType: "debian-12"}).Error)
	r := machineTemplateRouter(t, db, f.teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{
		"mode": "freeze", "compatible_instance_types": []map[string]any{{"instance_type": "alpine-3"}},
	})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, []string{"alpine-3"}, templateImages(t, db, f.template.ID))
	assert.Equal(t, []string{"debian-12"}, templateImages(t, db, labTemplateID(t, db, f.ownLab.ID)))
}

// An edit that changes nothing never freezes nor asks: it saves.
func TestMachineTemplateEdit_InUseNoOp_SavedWithoutFreezing(t *testing.T) {
	for _, mode := range []string{"", "freeze"} {
		t.Run("mode="+mode, func(t *testing.T) {
			db := freshTestDB(t)
			f := sharedTemplateInUse(t, db)
			require.NoError(t, db.Create(&models.ScenarioInstanceType{MachineTemplateID: &f.template.ID, InstanceType: "debian-12", OsType: "deb"}).Error)
			r := machineTemplateRouter(t, db, f.teacher, []string{"member"})

			body := map[string]any{
				"title": f.template.Title, "setup_script": f.template.SetupScript, "kind": f.template.Kind, "ports": []any{}, "disks": []any{},
				"compatible_instance_types": []map[string]any{{"instance_type": "debian-12", "os_type": "deb", "priority": 0}},
			}
			if mode != "" {
				body["mode"] = mode
			}
			w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), body)
			require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
			var frozen int64
			db.Model(&models.MachineTemplate{}).Where("frozen_at IS NOT NULL").Count(&frozen)
			assert.Zero(t, frozen, "a no-op never creates a frozen copy")
			assert.Equal(t, f.template.ID, labTemplateID(t, db, f.ownLab.ID))
		})
	}
}

// The distributions are cleaned the way a lab's are (BuildCompatibleInstanceTypes):
// names trimmed, blanks dropped, preference order becomes the priority.
func TestMachineTemplateEdit_Distributions_CleanedLikeALabs(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "box", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{
		"compatible_instance_types": []map[string]any{
			{"instance_type": " alpine-3 ", "priority": 5}, {"instance_type": "  ", "priority": 1}, {"instance_type": "debian-12", "priority": 0},
		},
	})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var images []models.ScenarioInstanceType
	require.NoError(t, db.Where("machine_template_id = ?", template.ID).Order("priority").Find(&images).Error)
	require.Len(t, images, 2)
	assert.Equal(t, "debian-12", images[0].InstanceType)
	assert.Equal(t, 0, images[0].Priority)
	assert.Equal(t, "alpine-3", images[1].InstanceType)
	assert.Equal(t, 1, images[1].Priority)
}

// The freeze, the new images and the template's columns are one write: when
// the columns cannot be saved, no frozen copy is left and no lab moved.
func TestMachineTemplateEdit_ColumnsFailToSave_NothingFrozen(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	r := machineTemplateRouter(t, db, f.teacher, []string{"member"})
	const failing = "test:fail_machine_template_columns"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(failing, func(tx *gorm.DB) {
		if tx.Statement.Table == "machine_templates" {
			if updates, ok := tx.Statement.Dest.(map[string]any); ok && updates["setup_script"] != nil {
				_ = tx.AddError(errors.New("column write refused"))
			}
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Update().Remove(failing) })

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2", "mode": "freeze"})
	require.NotEqual(t, http.StatusNoContent, w.Code)
	var frozen int64
	db.Model(&models.MachineTemplate{}).Where("frozen_at IS NOT NULL").Count(&frozen)
	assert.Zero(t, frozen)
	assert.Equal(t, f.template.ID, labTemplateID(t, db, f.ownLab.ID))
}

// A deleted organization grants no role: its teachers neither read nor edit
// its templates.
func TestMachineTemplate_TeacherOfADeletedOrganization_NeitherReadsNorEdits(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	require.NoError(t, db.Delete(&orgModels.Organization{}, "id = ?", orgID).Error)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.Empty(t, listedTemplateNames(t, r))
	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"title": "x"}).Code)
	assert.Equal(t, "router", reloadTemplate(t, db, template.ID).Title)
}

// Publishing is an administrator's call both ways: a teacher neither
// publishes nor withdraws a template.
func TestMachineTemplateEdit_TeacherWithdrawingAPublicTemplate_Forbidden(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"is_public": false}).Code)
	assert.True(t, reloadTemplate(t, db, template.ID).IsPublic)
}

// Only platform administrators change or delete a public template: other
// organizations' labs run on it. Its own organization's teachers copy it.
func TestMachineTemplate_PublicTemplate_OnlyAdministratorsChangeIt(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	public := makeTemplate(t, db, "router", &orgID, true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+public.ID.String(), map[string]any{"title": "x"}).Code)
	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodDelete, "/machine-templates/"+public.ID.String(), nil).Code)
	var one struct {
		CanManage bool `json:"can_manage"`
	}
	require.NoError(t, json.Unmarshal(callTemplates(t, r, http.MethodGet, "/machine-templates/"+public.ID.String(), nil).Body.Bytes(), &one))
	assert.False(t, one.CanManage)

	admin := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})
	assert.Equal(t, http.StatusNoContent, callTemplates(t, admin, http.MethodPatch, "/machine-templates/"+public.ID.String(), map[string]any{"title": "Edge"}).Code)
}

// Freezing a public template keeps the frozen copy public: the labs of other
// organizations that ran on it still read it, and may copy it.
func TestMachineTemplateEdit_FreezeOfAPublicTemplate_FrozenCopyStaysPublic(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	public := makeTemplate(t, db, "platform-debian", nil, true)
	lab := makeScenario(t, db, "lab", "someone", nil, false)
	pointLabAt(t, db, lab, public.ID)
	admin := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, admin, http.MethodPatch, "/machine-templates/"+public.ID.String(), map[string]any{"setup_script": "echo v2", "mode": "freeze"}).Code)
	assert.True(t, reloadTemplate(t, db, labTemplateID(t, db, lab.ID)).IsPublic)
}

// deletedLabOnTemplate is a template whose only lab was deleted.
func deletedLabOnTemplate(t *testing.T, db *gorm.DB) (string, models.MachineTemplate) {
	t.Helper()
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	lab := makeScenario(t, db, "lab", teacher, &orgID, false)
	pointLabAt(t, db, lab, template.ID)
	require.NoError(t, db.Delete(&models.Scenario{}, "id = ?", lab.ID).Error)
	return teacher, template
}

// No lab is ever restored: a deleted lab runs on nothing, so an edit needs no
// mode and freezes nothing.
func TestMachineTemplateEdit_OnlyADeletedLabOnIt_SavedWithoutFreezing(t *testing.T) {
	db := freshTestDB(t)
	teacher, template := deletedLabOnTemplate(t, db)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"setup_script": "echo v2"}).Code)
	var frozen int64
	db.Model(&models.MachineTemplate{}).Where("frozen_at IS NOT NULL").Count(&frozen)
	assert.Zero(t, frozen)
}

// Nor does a deleted lab hold the template back from deletion.
func TestMachineTemplateDelete_OnlyADeletedLabOnIt_Deleted(t *testing.T) {
	db := freshTestDB(t)
	teacher, template := deletedLabOnTemplate(t, db)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodDelete, "/machine-templates/"+template.ID.String(), nil).Code)
}

// lab_owned reaches the front, which groups a lab's own templates apart.
func TestMachineTemplateRead_LabOwnedReadBack(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "lab", teacher, &orgID, false)
	standalone := makeTemplate(t, db, "org-router", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	for id, want := range map[uuid.UUID]bool{lab.MainMachine().MachineTemplateID: true, standalone.ID: false} {
		var out struct {
			LabOwned bool `json:"lab_owned"`
		}
		w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+id.String(), nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		assert.Equal(t, want, out.LabOwned, "template %s", id)
	}
}

// Two freezes of one template at once: the second finds no lab left to move
// and keeps no copy of its own.
func TestFreezeForItsLabs_NoLabLeft_KeepsNoCopy(t *testing.T) {
	db := freshTestDB(t)
	template := makeTemplate(t, db, "router", nil, false)
	lab := makeScenario(t, db, "lab", "a", nil, false)
	pointLabAt(t, db, lab, template.ID)

	require.NoError(t, freezeErr(models.FreezeForItsLabs(db, &template, time.Now())))
	assert.ErrorIs(t, freezeErr(models.FreezeForItsLabs(db, &template, time.Now())), models.ErrNoLabToFreezeFor)
	var frozen int64
	db.Model(&models.MachineTemplate{}).Where("frozen_at IS NOT NULL").Count(&frozen)
	assert.Equal(t, int64(1), frozen)
}

// N1: who may edit comes before what state the template is in.
func TestMachineTemplateEdit_FrozenTemplateByAnOutsider_Forbidden(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", true)
	template := makeTemplate(t, db, "router", &orgID, true)
	require.NoError(t, db.Model(&template).Update("frozen_at", time.Now()).Error)
	r := machineTemplateRouter(t, db, learner, []string{"member"})

	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"title": "x"}).Code)
}

// N2: a template the caller cannot read answers as a missing one, on writes too.
func TestMachineTemplate_WriteToAnUnreadableTemplate_NotFound(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, _ := seedTemplateAuthor(t, db, "teacher", true)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", true)
	secret := makeTemplate(t, db, "secret", &otherOrg, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+secret.ID.String(), map[string]any{"title": "x"}).Code)
	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodDelete, "/machine-templates/"+secret.ID.String(), nil).Code)
}

// N4: the warning dialog tells the in-use 409 from the others by its code.
func TestMachineTemplateEdit_InUseConflict_HasItsOwnCode(t *testing.T) {
	db := freshTestDB(t)
	f := sharedTemplateInUse(t, db)
	r := machineTemplateRouter(t, db, f.teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+f.template.ID.String(), map[string]any{"setup_script": "echo v2"})
	require.Equal(t, http.StatusConflict, w.Code)
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "template_in_use", body.Error.Code)
}

// N5: no interfaces and no disks read as empty lists, legacy rows included.
func TestMachineTemplateRead_NoPortsNoDisks_EmptyLists(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "box", &orgID, false)
	require.NoError(t, db.Exec("UPDATE machine_templates SET ports = NULL, disks = NULL WHERE id = ?", template.ID).Error)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+template.ID.String(), nil)
	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, "[]", string(raw["ports"]))
	assert.Equal(t, "[]", string(raw["disks"]))
}

// NEW-3: a frozen copy's suffixed name and title still fit their columns.
func TestFreezeForItsLabs_LongestNameAndTitle_StillFit(t *testing.T) {
	db := freshTestDB(t)
	template := makeTemplate(t, db, strings.Repeat("n", 255), nil, false)
	require.NoError(t, db.Model(&template).Update("title", strings.Repeat("t", 500)).Error)
	template.Title = strings.Repeat("t", 500)
	lab := makeScenario(t, db, "lab", "a", nil, false)
	pointLabAt(t, db, lab, template.ID)

	require.NoError(t, freezeErr(models.FreezeForItsLabs(db, &template, time.Now())))
	frozen := reloadTemplate(t, db, labTemplateID(t, db, lab.ID))
	assert.LessOrEqual(t, utf8.RuneCountInString(frozen.Name), 255)
	assert.LessOrEqual(t, utf8.RuneCountInString(frozen.Title), 500)
	assert.True(t, strings.HasSuffix(frozen.Name, time.Now().Format(time.DateOnly)))
}

// NEW-3: an image that does not fit its columns is refused, not cut short.
func TestMachineTemplateEdit_ImageTooLong_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "box", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{
		"compatible_instance_types": []map[string]any{{"instance_type": "debian-12", "os_type": strings.Repeat("o", 51)}},
	})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// NEW-4: with the switch off, an administrator is told the switch is off,
// not that public templates are administrators' only.
func TestMachineTemplateEdit_SwitchOff_AdministratorToldTheSwitchIsOff(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, false)
	public := makeTemplate(t, db, "platform-debian", nil, true)
	admin := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})

	w := callTemplates(t, admin, http.MethodPatch, "/machine-templates/"+public.ID.String(), map[string]any{"title": "x"})
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "switched off")
}

// A lab's own template runs under that lab only: its teacher edits it under
// the lab without freezing a copy.
func TestMachineTemplateEdit_LabOwnedTemplateModeAll_ByItsTeacher_Edited(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "lab", teacher, &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+lab.MainMachine().MachineTemplateID.String(), map[string]any{"setup_script": "echo v2", "mode": "all"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, "echo v2", reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).SetupScript)

	w = callTemplates(t, r, http.MethodGet, "/machine-templates/"+lab.MainMachine().MachineTemplateID.String(), nil)
	var out struct {
		CanApplyToAll bool `json:"can_apply_to_all"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.True(t, out.CanApplyToAll)
}

// A lab's own template follows its lab's edit rights (CanManageScenario):
// teaching in the organization lets a teacher run a colleague's lab, never
// rewrite its machine.
func TestMachineTemplateEdit_ColleaguesLabOwnedTemplate_Forbidden(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	colleague := seedTemplateAuthorIn(t, db, orgID, "teacher", true)
	lab := makeScenario(t, db, "lab", author, &orgID, false)
	r := machineTemplateRouter(t, db, colleague, []string{"member"})
	path := "/machine-templates/" + lab.MainMachine().MachineTemplateID.String()

	for _, edit := range []map[string]any{{"setup_script": "echo theirs"}, {"setup_script": "echo theirs", "mode": "all"}, {"setup_script": "echo theirs", "mode": "freeze"}} {
		w := callTemplates(t, r, http.MethodPatch, path, edit)
		assert.Equal(t, http.StatusForbidden, w.Code, "%v", edit)
		assert.Contains(t, w.Body.String(), "another lab's own machine", "the refusal says why: the colleague has the role and the plan")
	}
	w := callTemplates(t, r, http.MethodDelete, path, nil)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "another lab's own machine")
	assert.NotEqual(t, "echo theirs", reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).SetupScript)
}

func TestMachineTemplateEdit_LabOwnedTemplate_ByAnOrganizationManager_Edited(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	manager := seedTemplateAuthorIn(t, db, orgID, "manager", true)
	lab := makeScenario(t, db, "lab", author, &orgID, false)
	r := machineTemplateRouter(t, db, manager, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+lab.MainMachine().MachineTemplateID.String(), map[string]any{"setup_script": "echo v2", "mode": "all"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, "echo v2", reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).SetupScript)
}

// The list says it per template: two lab-owned templates of one
// organization, by two authors, get two answers.
func TestMachineTemplateList_LabOwnedTemplates_CanManageFollowsEachLab(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	colleague := seedTemplateAuthorIn(t, db, orgID, "teacher", true)
	mine := makeScenario(t, db, "mine", author, &orgID, false)
	theirs := makeScenario(t, db, "theirs", colleague, &orgID, false)

	w := callTemplates(t, machineTemplateRouter(t, db, author, []string{"member"}), http.MethodGet, "/machine-templates", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []struct {
			ID            uuid.UUID `json:"id"`
			CanManage     bool      `json:"can_manage"`
			CanApplyToAll bool      `json:"can_apply_to_all"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	rights := map[uuid.UUID][2]bool{}
	for _, template := range page.Data {
		rights[template.ID] = [2]bool{template.CanManage, template.CanApplyToAll}
	}
	assert.Equal(t, [2]bool{true, true}, rights[mine.MainMachine().MachineTemplateID])
	assert.Equal(t, [2]bool{false, false}, rights[theirs.MainMachine().MachineTemplateID])
}

// A lab's own template outlives its lab, unused: it then follows the rule
// its lab followed, its author or a manager of the organization. A colleague
// teaching there does not get a deleted lab's machine to rewrite.
func TestMachineTemplate_UnusedLabOwnedTemplate_ItsAuthorOrAManagerOnly(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	colleague := seedTemplateAuthorIn(t, db, orgID, "teacher", true)
	manager := seedTemplateAuthorIn(t, db, orgID, "manager", true)
	lab := makeScenario(t, db, "lab", author, &orgID, false)
	require.NoError(t, db.Delete(&models.Scenario{}, "id = ?", lab.ID).Error)
	path := "/machine-templates/" + lab.MainMachine().MachineTemplateID.String()

	w := callTemplates(t, machineTemplateRouter(t, db, colleague, []string{"member"}), http.MethodPatch, path, map[string]any{"setup_script": "echo theirs"})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	for _, editor := range []string{author, manager} {
		w = callTemplates(t, machineTemplateRouter(t, db, editor, []string{"member"}), http.MethodPatch, path, map[string]any{"setup_script": "echo " + editor})
		assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	}
}

func listTemplateIDs(t *testing.T, r *gin.Engine, path string) []uuid.UUID {
	t.Helper()
	w := callTemplates(t, r, http.MethodGet, path, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	ids := []uuid.UUID{}
	for _, template := range page.Data {
		ids = append(ids, template.ID)
	}
	return ids
}

// Managers clean up what no lab uses: a deleted lab's own template, a frozen
// copy its labs left, a library template nobody picked. An archived lab
// still uses its template.
func TestMachineTemplateList_Unused_OnlyTemplatesNoLiveLabRunsOn(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	manager, orgID := seedTemplateAuthor(t, db, "manager", true)
	deletedLab := makeScenario(t, db, "deleted", manager, &orgID, false)
	require.NoError(t, db.Delete(&models.Scenario{}, "id = ?", deletedLab.ID).Error)
	archivedLab := makeScenario(t, db, "archived", manager, &orgID, false)
	require.NoError(t, db.Model(&models.Scenario{}).Where("id = ?", archivedLab.ID).Update("archived_at", time.Now()).Error)
	makeScenario(t, db, "live", manager, &orgID, false)
	unpicked := makeTemplate(t, db, "unpicked", &orgID, false)
	r := machineTemplateRouter(t, db, manager, []string{"member"})

	assert.ElementsMatch(t, []uuid.UUID{deletedLab.MainMachine().MachineTemplateID, unpicked.ID}, listTemplateIDs(t, r, "/machine-templates?unused=true"))
	assert.Len(t, listTemplateIDs(t, r, "/machine-templates"), 4, "without the filter, every template")
}

func TestMachineTemplateList_UnusedNone_EmptyPage(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	manager, orgID := seedTemplateAuthor(t, db, "manager", true)
	makeScenario(t, db, "live", manager, &orgID, false)

	assert.Empty(t, listTemplateIDs(t, machineTemplateRouter(t, db, manager, []string{"member"}), "/machine-templates?unused=true"))
}

func TestMachineTemplateList_UnusedForAnAdministrator_EveryOrganizations(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	_, orgA := seedTemplateAuthor(t, db, "manager", true)
	_, orgB := seedTemplateAuthor(t, db, "manager", true)
	unusedA := makeTemplate(t, db, "a", &orgA, false)
	unusedB := makeTemplate(t, db, "b", &orgB, false)
	makeScenario(t, db, "live", "someone", &orgA, false)

	ids := listTemplateIDs(t, machineTemplateRouter(t, db, "admin-1", []string{"administrator"}), "/machine-templates?unused=true")
	assert.ElementsMatch(t, []uuid.UUID{unusedA.ID, unusedB.ID}, ids)
}

type templateUseAnswer struct {
	UsedByLabs int        `json:"used_by_labs"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func readTemplateUse(t *testing.T, r *gin.Engine, id uuid.UUID) templateUseAnswer {
	t.Helper()
	w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+id.String(), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out templateUseAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

// How much a template serves, for a manager deciding what to clean up: the
// labs on it now (the usage route's count), and its last run, a deleted lab's
// runs included.
func TestMachineTemplateRead_UsedByLabsAndLastUsedAt(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	manager, orgID := seedTemplateAuthor(t, db, "manager", true)
	shared := makeTemplate(t, db, "router", &orgID, false)
	labA := makeScenario(t, db, "a", manager, &orgID, false)
	labB := makeScenario(t, db, "b", "colleague", &orgID, false)
	pointLabAt(t, db, labA, shared.ID)
	pointLabAt(t, db, labB, shared.ID)
	lastRun := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, started := range []time.Time{lastRun.Add(-48 * time.Hour), lastRun} {
		require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: labB.ID, UserID: "learner", Status: "completed", StartedAt: started}).Error)
	}
	gone := makeScenario(t, db, "gone", manager, &orgID, false)
	require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: gone.ID, UserID: "learner", Status: "completed", StartedAt: lastRun}).Error)
	require.NoError(t, db.Delete(&models.Scenario{}, "id = ?", gone.ID).Error)
	r := machineTemplateRouter(t, db, manager, []string{"member"})

	used := readTemplateUse(t, r, shared.ID)
	usage, err := scenarioHooks.MachineTemplateUsageFor(db, shared.ID, manager, []string{"member"})
	require.NoError(t, err)
	assert.Equal(t, 2, used.UsedByLabs)
	assert.Equal(t, len(usage.Labs)+usage.OtherCount, used.UsedByLabs, "the usage route's count")
	require.NotNil(t, used.LastUsedAt)
	assert.WithinDuration(t, lastRun, *used.LastUsedAt, time.Second)

	orphan := readTemplateUse(t, r, gone.MainMachine().MachineTemplateID)
	assert.Zero(t, orphan.UsedByLabs)
	require.NotNil(t, orphan.LastUsedAt, "its deleted lab's runs count")

	assert.Nil(t, readTemplateUse(t, r, makeTemplate(t, db, "never", &orgID, false).ID).LastUsedAt)
}

func promoteRouter(t *testing.T, db *gorm.DB, userID string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	r.POST("/api/v1/machine-templates/:id/promote", scenarioController.NewMachineTemplateController(db).Promote)
	return r
}

// A lab's own machine joins the library: every teacher of the organization
// may then pick it and edit it, and its lab keeps running on it.
func TestMachineTemplatePromote_ByItsLabsAuthor_JoinsTheLibrary(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	colleague := seedTemplateAuthorIn(t, db, orgID, "teacher", true)
	lab := makeScenario(t, db, "lab", author, &orgID, false)

	w := callTemplates(t, promoteRouter(t, db, author), http.MethodPost, "/machine-templates/"+lab.MainMachine().MachineTemplateID.String()+"/promote", nil)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	assert.False(t, reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).LabOwned)
	assert.Equal(t, lab.MainMachine().MachineTemplateID, labTemplateID(t, db, lab.ID), "the lab keeps its machine")
	w = callTemplates(t, machineTemplateRouter(t, db, colleague, []string{"member"}), http.MethodGet, "/machine-templates/"+lab.MainMachine().MachineTemplateID.String(), nil)
	var out struct {
		CanManage bool `json:"can_manage"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.True(t, out.CanManage, "a library template is every template author's of the organization")
}

func TestMachineTemplatePromote_AColleaguesLabTemplate_Forbidden(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	colleague := seedTemplateAuthorIn(t, db, orgID, "teacher", true)
	lab := makeScenario(t, db, "lab", author, &orgID, false)

	w := callTemplates(t, promoteRouter(t, db, colleague), http.MethodPost, "/machine-templates/"+lab.MainMachine().MachineTemplateID.String()+"/promote", nil)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.True(t, reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).LabOwned)
}

// A frozen copy is kept for the labs that ran on it: it is neither edited
// nor picked, so it has nothing to do in the library.
func TestMachineTemplatePromote_FrozenCopy_Conflict(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	manager, orgID := seedTemplateAuthor(t, db, "manager", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	lab := makeScenario(t, db, "lab", manager, &orgID, false)
	pointLabAt(t, db, lab, template.ID)
	require.NoError(t, freezeErr(models.FreezeForItsLabs(db, &template, time.Now())))
	frozenID := labTemplateID(t, db, lab.ID)

	w := callTemplates(t, promoteRouter(t, db, manager), http.MethodPost, "/machine-templates/"+frozenID.String()+"/promote", nil)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.True(t, reloadTemplate(t, db, frozenID).LabOwned)
}

func TestMachineTemplatePromote_LibraryTemplate_NothingToDo(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)

	w := callTemplates(t, promoteRouter(t, db, teacher), http.MethodPost, "/machine-templates/"+template.ID.String()+"/promote", nil)
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

// Deleting a template a deleted lab's runs ran on keeps the evidence: the
// row is soft-deleted, and the lab still names it and finds it unscoped.
func TestMachineTemplateDelete_SoftDelete_PastRunsStillFindTheirTemplate(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	manager, orgID := seedTemplateAuthor(t, db, "manager", true)
	lab := makeScenario(t, db, "lab", manager, &orgID, false)
	require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: lab.ID, UserID: "learner", Status: "completed", StartedAt: time.Now()}).Error)
	require.NoError(t, db.Delete(&models.Scenario{}, "id = ?", lab.ID).Error)

	w := callTemplates(t, machineTemplateRouter(t, db, manager, []string{"member"}), http.MethodDelete, "/machine-templates/"+lab.MainMachine().MachineTemplateID.String(), nil)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	assert.False(t, templateLive(t, db, lab.MainMachine().MachineTemplateID))
	var run models.ScenarioSession
	require.NoError(t, db.First(&run, "scenario_id = ?", lab.ID).Error)
	var ranOn models.ScenarioMachine
	require.NoError(t, db.Unscoped().First(&ranOn, "scenario_id = ?", run.ScenarioID).Error)
	var template models.MachineTemplate
	require.NoError(t, db.Unscoped().First(&template, "id = ?", ranOn.MachineTemplateID).Error, "the run's lab machine still names its template, found unscoped")
	assert.Equal(t, lab.MainMachine().MachineTemplateID, template.ID)
}

// Deleting an unused lab template is a manager's call: its author may still
// edit or promote it, not remove what the organization's past runs ran on.
func TestMachineTemplateDelete_UnusedLabOwnedTemplate_ManagersOnly(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	manager := seedTemplateAuthorIn(t, db, orgID, "manager", true)
	lab := makeScenario(t, db, "lab", author, &orgID, false)
	require.NoError(t, db.Delete(&models.Scenario{}, "id = ?", lab.ID).Error)
	path := "/machine-templates/" + lab.MainMachine().MachineTemplateID.String()

	w := callTemplates(t, machineTemplateRouter(t, db, author, []string{"member"}), http.MethodDelete, path, nil)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.True(t, templateLive(t, db, lab.MainMachine().MachineTemplateID))

	w = callTemplates(t, machineTemplateRouter(t, db, manager, []string{"member"}), http.MethodDelete, path, nil)
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

// The editor lists what the lab may run on (models.TemplatesALabMayRunOn):
// the library of its organization, public templates and the lab's own one,
// not the other labs' own templates, used or not. It does not grow with
// them.
func TestMachineTemplateList_ForLab_WhatTheLabMayRunOn(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "lab", teacher, &orgID, false)
	makeScenario(t, db, "colleagues", "colleague", &orgID, false)
	gone := makeScenario(t, db, "gone", teacher, &orgID, false)
	require.NoError(t, db.Delete(&models.Scenario{}, "id = ?", gone.ID).Error)
	library := makeTemplate(t, db, "router", &orgID, false)
	public := makeTemplate(t, db, "debian", nil, true)
	makeTemplate(t, db, "elsewhere", &otherOrg, false)

	ids := listTemplateIDs(t, machineTemplateRouter(t, db, teacher, []string{"member"}), "/machine-templates?for_lab="+lab.ID.String())
	assert.ElementsMatch(t, []uuid.UUID{lab.MainMachine().MachineTemplateID, library.ID, public.ID}, ids)
}

func TestMachineTemplateList_ForAnUnknownLab_EmptyPage(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	makeTemplate(t, db, "router", &orgID, false)

	assert.Empty(t, listTemplateIDs(t, machineTemplateRouter(t, db, teacher, []string{"member"}), "/machine-templates?for_lab="+uuid.NewString()))
}

// Each read tells the caller's update and delete permissions, from the
// declared rules: a teacher who authors templates edits and deletes the
// library's, edits their own lab's template but leaves deleting it to a
// manager, and only reads a public one.
func TestMachineTemplateRead_PermissionsFollowTheDeclaredRules(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	library := makeTemplate(t, db, "library", &orgID, false)
	public := makeTemplate(t, db, "public", nil, true)
	labOwn := makeScenario(t, db, "lab", teacher, &orgID, false).MainMachine().MachineTemplateID
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	for id, want := range map[uuid.UUID]access.RowPermissions{
		library.ID: {Update: true, Delete: true},
		public.ID:  {},
		labOwn:     {Update: true},
	} {
		w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+id.String(), nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var read struct {
			Permissions access.RowPermissions `json:"permissions"`
			CanManage   bool                  `json:"can_manage"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &read))
		assert.Equal(t, want, read.Permissions, id)
		assert.Equal(t, want.Update, read.CanManage, "can_manage stays for the front: %s", id)
	}
}

// A frozen copy shares its original's recipe. On one list page, the
// template that asks for builds shows them; the one that does not, none.
func TestMachineTemplateList_SharedRecipe_BuildsOnlyOnTheTemplateAskingForThem(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	prebuilt := makeTemplate(t, db, "prebuilt", &orgID, false)
	plain := makeTemplate(t, db, "plain", &orgID, false)
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", prebuilt.ID).Updates(map[string]any{"prebuild": true, "recipe_hash": "a1b2c3d4e5f60718"}).Error)
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", plain.ID).Update("recipe_hash", "a1b2c3d4e5f60718").Error)
	require.NoError(t, db.Create(&models.TemplateBuild{Hash: "a1b2c3d4e5f60718", Backend: "b1", Status: models.TemplateBuildReady}).Error)

	w := callTemplates(t, machineTemplateRouter(t, db, teacher, []string{"member"}), http.MethodGet, "/machine-templates", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var page struct {
		Data []struct {
			Name   string            `json:"name"`
			Builds []json.RawMessage `json:"builds"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	builds := map[string]int{}
	for _, template := range page.Data {
		builds[template.Name] = len(template.Builds)
	}
	assert.Equal(t, map[string]int{"prebuilt": 1, "plain": 0}, builds)
}

// Only ?unused=true filters: any other value lists what the plain list does.
func TestMachineTemplateList_UnusedOtherThanTrue_KeepsEveryTemplate(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	manager, orgID := seedTemplateAuthor(t, db, "manager", true)
	used := makeScenario(t, db, "used", manager, &orgID, false).MainMachine().MachineTemplateID
	unpicked := makeTemplate(t, db, "unpicked", &orgID, false)
	r := machineTemplateRouter(t, db, manager, []string{"member"})

	all := listTemplateIDs(t, r, "/machine-templates")
	assert.ElementsMatch(t, []uuid.UUID{used, unpicked.ID}, all)
	assert.ElementsMatch(t, all, listTemplateIDs(t, r, "/machine-templates?unused=false"))
}

// While machine templates are switched off, an administrator's writes are
// refused too, and the permissions a read tells say so.
func TestMachineTemplateRead_SwitchedOff_AdministratorsPermissionsMatchTheRefusedWrite(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, false)
	_, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "library", &orgID, false)
	admin := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})

	w := callTemplates(t, admin, http.MethodGet, "/machine-templates/"+template.ID.String(), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var read struct {
		Permissions access.RowPermissions `json:"permissions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &read))
	assert.Equal(t, access.RowPermissions{}, read.Permissions)
	assert.Equal(t, http.StatusForbidden, callTemplates(t, admin, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"title": "x"}).Code)
}

// A lab ?for_lab cannot be read for is an outage, not "no template fits".
func TestMachineTemplateList_ForLab_DatabaseError_Answers500(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	makeTemplate(t, db, "library", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})
	require.NoError(t, db.Exec("ALTER TABLE scenarios RENAME TO scenarios_away").Error)
	t.Cleanup(func() { db.Exec("ALTER TABLE scenarios_away RENAME TO scenarios") })

	w := callTemplates(t, r, http.MethodGet, "/machine-templates?for_lab="+uuid.NewString(), nil)
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
}

// A caller with no user reads no template, a public one included: the read
// rule admits logged-in members only.
func TestMachineTemplateRead_NoUser_ReadsNone(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	public := makeTemplate(t, db, "public", nil, true)
	r := machineTemplateRouter(t, db, "", nil)

	assert.Empty(t, listTemplateIDs(t, r, "/machine-templates"))
	assert.Equal(t, http.StatusNotFound, callTemplates(t, r, http.MethodGet, "/machine-templates/"+public.ID.String(), nil).Code)
}
