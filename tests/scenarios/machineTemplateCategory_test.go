package scenarios_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

func makeCategory(t *testing.T, db *gorm.DB, name string) models.MachineTemplateCategory {
	t.Helper()
	category := models.MachineTemplateCategory{Name: name}
	require.NoError(t, db.Create(&category).Error)
	return category
}

// categoryRouter serves the generic category routes as an administrator
// uses them, with the production registration and hooks.
func categoryRouter(t *testing.T, db *gorm.DB) *gin.Engine {
	t.Helper()
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterMachineTemplateCategory(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	for _, hook := range scenarioHooks.NewMachineTemplateCategoryHooks(db) {
		_ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName())
		require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(hook))
		name := hook.GetName()
		t.Cleanup(func() { _ = hooks.GlobalHookRegistry.UnregisterHook(name) })
	}
	gen := entityManagementController.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", "admin-1")
		c.Set("userRoles", []string{"administrator"})
		c.Next()
	})
	api.POST("/machine-template-categories", gen.AddEntity)
	api.PATCH("/machine-template-categories/:id", gen.EditEntity)
	api.DELETE("/machine-template-categories/:id", func(c *gin.Context) { gen.DeleteEntity(c, true) })
	return r
}

func TestMachineTemplateCategoryCreate_NameTrimmedAndRequired(t *testing.T) {
	db := freshTestDB(t)
	r := categoryRouter(t, db)

	w := callTemplates(t, r, http.MethodPost, "/machine-template-categories", map[string]any{"name": "  Réseau  ", "display_order": 2})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var saved models.MachineTemplateCategory
	require.NoError(t, db.First(&saved).Error)
	assert.Equal(t, "Réseau", saved.Name)
	assert.Equal(t, 2, saved.DisplayOrder)

	assert.Equal(t, http.StatusBadRequest, callTemplates(t, r, http.MethodPost, "/machine-template-categories", map[string]any{"name": "   "}).Code)
	assert.Equal(t, http.StatusBadRequest, callTemplates(t, r, http.MethodPatch, "/machine-template-categories/"+saved.ID.String(), map[string]any{"name": ""}).Code)
}

func TestMachineTemplateCategoryDelete_TemplatesKeepNoCategory(t *testing.T) {
	db := freshTestDB(t)
	r := categoryRouter(t, db)
	category := makeCategory(t, db, "Réseau")
	template := makeTemplate(t, db, "router", nil, true)
	require.NoError(t, db.Model(&template).Update("category_id", category.ID).Error)

	w := callTemplates(t, r, http.MethodDelete, "/machine-template-categories/"+category.ID.String(), nil)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Nil(t, reloadTemplate(t, db, template.ID).CategoryID)
}

// A category files the template in the library; the labs running on it see
// no change, so the edit asks no mode.
func TestMachineTemplateEdit_Category_SavedWithoutAModeAndRead(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	category := makeCategory(t, db, "Réseau")
	r := machineTemplateRouter(t, db, teacher, []string{"member"})
	path := "/machine-templates/" + lab.MainMachine().MachineTemplateID.String()

	w := callTemplates(t, r, http.MethodPatch, path, map[string]any{"category_id": category.ID.String()})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	require.NotNil(t, reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).CategoryID)

	w = callTemplates(t, r, http.MethodGet, path, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out struct {
		Category *struct {
			ID   uuid.UUID `json:"id"`
			Name string    `json:"name"`
		} `json:"category"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.NotNil(t, out.Category)
	assert.Equal(t, category.ID, out.Category.ID)
	assert.Equal(t, "Réseau", out.Category.Name)

	w = callTemplates(t, r, http.MethodPatch, path, map[string]any{"category_id": ""})
	require.Equal(t, http.StatusNoContent, w.Code, "an empty id takes the category off: "+w.Body.String())
	assert.Nil(t, reloadTemplate(t, db, lab.MainMachine().MachineTemplateID).CategoryID)
}

func TestMachineTemplateEdit_NullCategory_TakesItOff(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	category := makeCategory(t, db, "Réseau")
	require.NoError(t, db.Model(&template).Update("category_id", category.ID).Error)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"category_id": nil})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Nil(t, reloadTemplate(t, db, template.ID).CategoryID)

	require.NoError(t, db.Model(&template).Update("category_id", category.ID).Error)
	w = callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"title": "Edge"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.NotNil(t, reloadTemplate(t, db, template.ID).CategoryID, "an edit that does not name the category keeps it")
}

func TestMachineTemplateEdit_UnknownCategory_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	for _, id := range []string{uuid.NewString(), "not-a-uuid"} {
		w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"category_id": id})
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	}
	assert.Nil(t, reloadTemplate(t, db, template.ID).CategoryID)
}

func TestMachineTemplateCreate_Category_Saved(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	category := makeCategory(t, db, "Systèmes")
	r := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})

	w := callTemplates(t, r, http.MethodPost, "/machine-templates", map[string]any{
		"name": "debian-base", "title": "Debian", "instance_type": "s", "category_id": category.ID.String(),
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var out struct {
		ID       uuid.UUID `json:"id"`
		Category *struct {
			Name string `json:"name"`
		} `json:"category"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.NotNil(t, out.Category, "the create answer names the category")
	assert.Equal(t, "Systèmes", out.Category.Name)
	var categories int64
	require.NoError(t, db.Model(&models.MachineTemplateCategory{}).Count(&categories).Error)
	assert.Equal(t, int64(1), categories, "the template points at the category, never copies it")
	saved := reloadTemplate(t, db, out.ID)
	require.NotNil(t, saved.CategoryID)
	assert.Equal(t, category.ID, *saved.CategoryID)

	w = callTemplates(t, r, http.MethodPost, "/machine-templates", map[string]any{
		"name": "debian-2", "title": "Debian", "instance_type": "s", "category_id": uuid.NewString(),
	})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// The English name is optional: trimmed, blank saves none, and it has the
// French name's length limit.
func TestMachineTemplateCategoryCreate_EnglishName_OptionalAndTrimmed(t *testing.T) {
	db := freshTestDB(t)
	r := categoryRouter(t, db)

	w := callTemplates(t, r, http.MethodPost, "/machine-template-categories", map[string]any{
		"name": "Réseau", "name_en": "  Networking ", "description_en": "Routers and firewalls"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var saved models.MachineTemplateCategory
	require.NoError(t, db.First(&saved).Error)
	require.NotNil(t, saved.NameEn)
	assert.Equal(t, "Networking", *saved.NameEn)
	require.NotNil(t, saved.DescriptionEn)
	assert.Equal(t, "Routers and firewalls", *saved.DescriptionEn)

	w = callTemplates(t, r, http.MethodPatch, "/machine-template-categories/"+saved.ID.String(), map[string]any{"name_en": "  "})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	require.NoError(t, db.First(&saved, "id = ?", saved.ID).Error)
	assert.Nil(t, saved.NameEn, "a blank English name saves none")

	tooLong := "Routers, firewalls and other network gear"
	assert.Equal(t, http.StatusBadRequest, callTemplates(t, r, http.MethodPost, "/machine-template-categories", map[string]any{"name": "Web", "name_en": tooLong}).Code)
	assert.Equal(t, http.StatusBadRequest, callTemplates(t, r, http.MethodPatch, "/machine-template-categories/"+saved.ID.String(), map[string]any{"name_en": tooLong}).Code)
}
