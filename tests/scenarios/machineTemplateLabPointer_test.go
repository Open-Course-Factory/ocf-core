package scenarios_test

// A lab runs on a template its author can read, and a machine other labs
// share is edited on the template, never through one lab.

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
)

func labTemplateID(t *testing.T, db *gorm.DB, labID uuid.UUID) uuid.UUID {
	t.Helper()
	var lab models.Scenario
	require.NoError(t, db.First(&lab, "id = ?", labID).Error)
	require.NotNil(t, lab.MachineTemplateID)
	return *lab.MachineTemplateID
}

func TestScenarioPatch_PointAtAReadableTemplate_RunsOnIt(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": public.ID})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, public.ID, labTemplateID(t, db, lab.ID))
}

func TestScenarioPatch_PointAtAnUnreadableTemplate_Refused(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	_, otherOrg := seedTemplateAuthor(t, db, "teacher", false)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	secret := makeTemplate(t, db, "secret", &otherOrg, false)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": secret.ID})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, *lab.MachineTemplateID, labTemplateID(t, db, lab.ID))
}

func TestScenarioPatch_PointAtATemplateAndEditTheMachine_Refused(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"machine_template_id": public.ID, "setup_script": "echo mine"})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "echo shared-debian", reloadTemplate(t, db, public.ID).SetupScript)
}

// Through the lab, an author would rewrite a machine other labs run on,
// without the warning the template editor shows.
func TestScenarioPatch_MachineFieldOnASharedTemplate_Conflict(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	pointLabAt(t, db, lab, public.ID)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"setup_script": "echo mine"})
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "echo shared-debian", reloadTemplate(t, db, public.ID).SetupScript)
}

func TestScenarioPatch_MachineFieldOnTheLabsOwnTemplate_Written(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	lab := makeScenario(t, db, "web-lab", teacher, &orgID, false)
	r := setupScenarioPatchRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/scenarios/"+lab.ID.String(), map[string]any{"setup_script": "echo mine"}).Code)
	assert.Equal(t, "echo mine", reloadTemplate(t, db, *lab.MachineTemplateID).SetupScript)
}
