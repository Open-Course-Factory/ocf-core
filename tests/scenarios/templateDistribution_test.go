package scenarios_test

// A machine template names the distribution a launch would give it, a lab's
// own template included, whose instance_type holds only a size.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// templateDistributions lists the machine templates as an administrator and
// answers each one's distribution by name, absent when the list gave none.
func (f labRunFixture) templateDistributions(t *testing.T) map[string]any {
	t.Helper()
	w := callTemplates(t, machineTemplateRouter(t, f.db, "admin", []string{"administrator"}), http.MethodGet, "/machine-templates", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	distributions := map[string]any{}
	for _, template := range body.Data {
		distributions[template["name"].(string)] = template["distribution"]
	}
	return distributions
}

func TestMachineTemplateList_NamesEachTemplatesDistribution(t *testing.T) {
	f := newLabRunFixture(t, true, 2)

	assert.Equal(t, "debian", f.templateDistributions(t)["router"], "a size and an os type resolve to the catalogue's debian")
}

func TestMachineTemplateList_CatalogueUnreadable_NoDistribution(t *testing.T) {
	f := newLabRunFixture(t, true, 2)
	f.tt.catalogStatus = http.StatusServiceUnavailable

	distributions := f.templateDistributions(t)

	assert.Contains(t, distributions, "router")
	assert.Nil(t, distributions["router"])
}
