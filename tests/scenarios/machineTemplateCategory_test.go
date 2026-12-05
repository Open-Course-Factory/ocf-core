package scenarios_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A category files the template in the library; the labs running on it
// see no change, so the edit asks no mode.
func TestMachineTemplateEdit_Category_SavedTrimmedWithoutAMode(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+lab.MachineTemplateID.String(), map[string]any{"category": "  Réseau  "})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, "Réseau", reloadTemplate(t, db, *lab.MachineTemplateID).Category)

	w = callTemplates(t, r, http.MethodGet, "/machine-templates/"+lab.MachineTemplateID.String(), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out struct {
		Category string `json:"category"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, "Réseau", out.Category)
}

func TestMachineTemplateEdit_CategoryOver40Characters_Refused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"category": strings.Repeat("é", 41)})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Empty(t, reloadTemplate(t, db, template.ID).Category)

	w = callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"category": " " + strings.Repeat("é", 40) + " "})
	assert.Equal(t, http.StatusNoContent, w.Code, "40 once trimmed: "+w.Body.String())
}

func TestMachineTemplateCreate_Category_SavedTrimmed(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	r := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})

	w := callTemplates(t, r, http.MethodPost, "/machine-templates", map[string]any{
		"name": "debian-base", "title": "Debian", "instance_type": "s", "category": " Systèmes ",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var out struct {
		ID       string `json:"id"`
		Category string `json:"category"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, "Systèmes", out.Category)
}
