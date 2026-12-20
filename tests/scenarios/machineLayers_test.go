package scenarios_test

// A machine template may boot, in the learner's browser, extra image layers
// over the network layer (MachineTemplate.MachineLayers), from the platform's
// list (models.LocalMachineLayers): k3s for a Kubernetes lab.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
)

func TestMachineTemplate_MachineLayers_FromTheListSaved_OthersRefused(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})
	body := func(name, layers string, prebuild bool) map[string]any {
		return map[string]any{"name": name, "title": name, "instance_type": "s", "organization_id": orgID,
			"machine_layers": layers, "prebuild": prebuild}
	}

	w := callTemplates(t, r, http.MethodPost, "/machine-templates", body("k3s-node", `["k3s"]`, false))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	created := createdTemplate(t, db, w.Body.Bytes())
	assert.Equal(t, `["k3s"]`, created.MachineLayers)

	w = callTemplates(t, r, http.MethodPost, "/machine-templates", body("docker-node", `["docker"]`, false))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "k3s", "the refusal names the list")
	w = callTemplates(t, r, http.MethodPost, "/machine-templates", body("prebuilt-k3s", `["k3s"]`, true))
	assert.Equal(t, http.StatusBadRequest, w.Code, "a template booting layers is not prebuilt: %s", w.Body.String())

	plain := makeTemplate(t, db, "plain", &orgID, false)
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+plain.ID.String(),
		map[string]any{"machine_layers": `["k3s"]`}).Code)
	assert.Equal(t, `["k3s"]`, reloadTemplate(t, db, plain.ID).MachineLayers)
}

// A copy of a template (a lab's duplicate, a frozen version) boots what it
// boots.
func TestMachineTemplate_ACopyKeepsTheMachineLayers(t *testing.T) {
	assert.Equal(t, `["k3s"]`, models.MachineTemplate{MachineLayers: `["k3s"]`}.MachineCopy().MachineLayers)
}
