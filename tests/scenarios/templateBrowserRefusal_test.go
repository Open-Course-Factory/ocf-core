package scenarios_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
)

// A template says, as core judges it (LabNetwork.RefusedBy), why the browser
// cannot run its machine: the page reads it instead of a rule of its own.
func TestMachineTemplateRead_SaysWhyTheBrowserCannotRunIt(t *testing.T) {
	db := freshTestDB(t)
	debian := makeTemplate(t, db, "debian", nil, true)
	require.NoError(t, db.Model(&debian).Update("os_type", "deb").Error)
	alpine := makeTemplate(t, db, "alpine", nil, true)
	require.NoError(t, db.Create(&models.ScenarioInstanceType{MachineTemplateID: &alpine.ID, InstanceType: "alpine", OsType: "apk"}).Error)
	vm := makeTemplate(t, db, "vm", nil, true)
	require.NoError(t, db.Model(&vm).Update("instance_kind", models.InstanceKindVM).Error)
	r := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})

	for template, want := range map[string]string{
		debian.ID.String(): "",
		alpine.ID.String(): models.LocalLabRunNoImage,
		vm.ID.String():     models.LocalLabRunNeedsServer,
	} {
		w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+template, nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var read map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &read))
		assert.Equal(t, want, read["browser_refusal"], read["name"])
	}
}
