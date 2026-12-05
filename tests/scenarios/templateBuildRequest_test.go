package scenarios_test

// Saving a template with Prebuild on asks every connected backend to build
// its recipe, and keeps each answer where the template's readers see it.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
)

// prebuildableTemplate is a Debian template of a teacher's organization,
// with a setup script that needs the network to install.
func prebuildableTemplate(t *testing.T, db *gorm.DB) (string, models.MachineTemplate) {
	t.Helper()
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := models.MachineTemplate{Name: "web", Title: "Web", OrganizationID: &orgID, InstanceType: "S", OsType: "deb",
		Kind: models.MachineKindServer, InstanceKind: models.InstanceKindContainer, SetupScript: "apt-get install -y nginx",
		BuildFeatures: `["network"]`, CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "debian-12"}}}
	require.NoError(t, db.Create(&template).Error)
	return teacher, reloadTemplate(t, db, template.ID)
}

func storedBuilds(db *gorm.DB, hash string) []models.TemplateBuild {
	builds, _ := models.TemplateBuildsOf(db, hash)
	return builds
}

func TestTemplateBuild_PrebuildSaved_EveryConnectedBackendAsked(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"prebuild": true}).Code)

	require.Eventually(t, func() bool { return len(storedBuilds(db, template.RecipeHash)) == 1 }, 5*time.Second, 20*time.Millisecond)
	requests := fake.requested()
	require.Len(t, requests, 1, "b2 is not connected")
	assert.Equal(t, "b1", requests[0].Backend)
	assert.Equal(t, template.RecipeHash, requests[0].Hash)
	assert.Equal(t, "debian-12", requests[0].Distribution)
	assert.Equal(t, "S", requests[0].Size)
	assert.Equal(t, map[string]bool{"network": true}, requests[0].Features, "the build gets its build features")
	assert.Equal(t, "apt-get install -y nginx", requests[0].Script)
	assert.Equal(t, models.TemplateBuildBuilding, storedBuilds(db, template.RecipeHash)[0].Status)

	w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+template.ID.String(), nil)
	var out struct {
		Builds []struct {
			Backend string `json:"backend"`
			Status  string `json:"status"`
		} `json:"builds"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Len(t, out.Builds, 1)
	assert.Equal(t, "b1", out.Builds[0].Backend)
	assert.Equal(t, "building", out.Builds[0].Status)
}

// A tt-backend older than template builds answers the route with 404: the
// save still succeeds, the build says why there is none, runs go on uncached.
func TestTemplateBuild_TerminalServerWithoutBuilds_Unsupported(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	fake.withoutBuildRoutes = true
	teacher, template := prebuildableTemplate(t, db)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"prebuild": true}).Code)

	require.Eventually(t, func() bool { return len(storedBuilds(db, template.RecipeHash)) == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, models.TemplateBuildUnsupported, storedBuilds(db, template.RecipeHash)[0].Status)
}

func TestTemplateBuild_PrebuildOff_NothingAsked(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"title": "Web server"}).Code)
	assert.Never(t, func() bool { return len(fake.requested()) > 0 }, 200*time.Millisecond, 20*time.Millisecond)
}
