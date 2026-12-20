package scenarios_test

// Lab tags are a list the platform keeps: an administrator writes them, every
// member reads them, and a lab names its own by key (Scenario.TagKeys).

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// labTagRouter serves the generic tag routes as an administrator uses them,
// with the production registration and hooks.
func labTagRouter(t *testing.T, db *gorm.DB) *gin.Engine {
	t.Helper()
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterLabTag(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	for _, hook := range scenarioHooks.NewLabTagHooks(db) {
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
	api.POST("/lab-tags", gen.AddEntity)
	api.PATCH("/lab-tags/:id", gen.EditEntity)
	api.DELETE("/lab-tags/:id", func(c *gin.Context) { gen.DeleteEntity(c, true) })
	return r
}

func labTag(key string) map[string]any {
	return map[string]any{"key": key, "name_fr": "Réseau", "name_en": "Networking", "color": models.LabTagColorViolet, "position": 3}
}

func withField(tag map[string]any, field string, value any) map[string]any {
	tag[field] = value
	return tag
}

func TestLabTagCreate_ValidSaved_InvalidRefused(t *testing.T) {
	db := freshTestDB(t)
	r := labTagRouter(t, db)

	w := callTemplates(t, r, http.MethodPost, "/lab-tags", labTag("network"))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var saved models.LabTag
	require.NoError(t, db.First(&saved, "key = ?", "network").Error)
	assert.Equal(t, "Réseau", saved.NameFr)
	assert.Equal(t, "Networking", saved.NameEn)
	assert.Equal(t, models.LabTagColorViolet, saved.Color)
	assert.Equal(t, 3, saved.Position)

	for name, body := range map[string]map[string]any{
		"a colour of no palette": withField(labTag("web"), "color", "orange"),
		"a key that is no slug":  withField(labTag("web"), "key", "Web Dev"),
		"no French name":         withField(labTag("web"), "name_fr", " "),
		"no English name":        withField(labTag("web"), "name_en", ""),
		"a key already used":     labTag("network"),
	} {
		w := callTemplates(t, r, http.MethodPost, "/lab-tags", body)
		assert.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", name, w.Body.String())
	}
}

// A lab names its tags by key: a key that changed would leave its labs naming
// a tag that is gone.
func TestLabTagEdit_KeyNeverChanges(t *testing.T) {
	db := freshTestDB(t)
	r := labTagRouter(t, db)
	w := callTemplates(t, r, http.MethodPost, "/lab-tags", labTag("network"))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	assert.Equal(t, http.StatusBadRequest, callTemplates(t, r, http.MethodPatch, "/lab-tags/"+created.ID, map[string]any{"key": "networks"}).Code)
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/lab-tags/"+created.ID, map[string]any{"name_en": "Networks", "color": models.LabTagColorNavy}).Code)
	var saved models.LabTag
	require.NoError(t, db.First(&saved, "id = ?", created.ID).Error)
	assert.Equal(t, "network", saved.Key)
	assert.Equal(t, "Networks", saved.NameEn)
	assert.Equal(t, models.LabTagColorNavy, saved.Color)
}

// A tag a lab carries is not deleted: the lab would name a tag that is gone.
// Once no lab carries it, it goes.
func TestLabTagDelete_RefusedWhileALabCarriesIt(t *testing.T) {
	db := freshTestDB(t)
	r := labTagRouter(t, db)
	w := callTemplates(t, r, http.MethodPost, "/lab-tags", labTag("network"))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	lab := models.Scenario{Name: "tagged", Title: "Tagged", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "S"}),
		CreatedByID: "author", TagKeys: []string{"linux-more", "network"}}
	require.NoError(t, db.Create(&lab).Error)

	w = callTemplates(t, r, http.MethodDelete, "/lab-tags/"+created.ID, nil)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	require.NoError(t, db.Model(&lab).Update("tag_keys", `["linux-more"]`).Error)
	w = callTemplates(t, r, http.MethodDelete, "/lab-tags/"+created.ID, nil)
	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

// A lab's tags read as the list the page draws: in the lab's order, each with
// its name in the reader's language and its colour. English reads the
// English name, any other language the French one, and an empty name falls
// back to the other. A key no tag has any more is left out.
func TestLabTagIndex_RefsInOrderAndLanguage(t *testing.T) {
	db := freshTestDB(t)
	seededLabTags(t, db)
	require.NoError(t, db.Model(&models.LabTag{}).Where("key = ?", "linux").Update("name_en", "").Error)
	index, err := services.LoadLabTagIndex(db)
	require.NoError(t, err)

	assert.Equal(t, []dto.LabTagRef{
		{Key: "network", Name: "Networking", Color: models.LabTagColorViolet},
		{Key: "linux", Name: "Linux et shell", Color: models.LabTagColorGreen},
	}, index.Refs([]string{"network", "gone", "linux"}, "en"))
	assert.Equal(t, []dto.LabTagRef{{Key: "network", Name: "Réseau", Color: models.LabTagColorViolet}}, index.Refs([]string{"network"}, "fr"))
	assert.Equal(t, []dto.LabTagRef{{Key: "network", Name: "Réseau", Color: models.LabTagColorViolet}}, index.Refs([]string{"network"}, "de"))
	assert.Equal(t, []dto.LabTagRef{}, index.Refs(nil, "fr"), "no tags is an empty list, never null")
}
