package scenarios_test

// Saving a template with Prebuild on asks every connected backend to build
// its recipe, and keeps each answer where the template's readers see it.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	"soli/formations/src/scenarios/services"
	ttServices "soli/formations/src/terminalTrainer/services"
)

// prebuildableTemplate is a Debian template of a teacher's organization,
// with a setup script that needs the network to install.
func prebuildableTemplate(t *testing.T, db *gorm.DB) (string, models.MachineTemplate) {
	t.Helper()
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	grantAuthorNetwork(t, db, teacher, true)
	template := models.MachineTemplate{Name: "web", Title: "Web", OrganizationID: &orgID, CreatedByID: teacher, InstanceType: "S", OsType: "deb",
		Kind: models.MachineKindServer, InstanceKind: models.InstanceKindContainer, SetupScript: "apt-get install -y nginx",
		BuildFeatures: `["network"]`, CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "debian-12"}}}
	require.NoError(t, db.Create(&template).Error)
	return teacher, reloadTemplate(t, db, template.ID)
}

// grantAuthorNetwork sets whether the author's plan grants the network.
func grantAuthorNetwork(t *testing.T, db *gorm.DB, author string, granted bool) {
	t.Helper()
	require.NoError(t, db.Exec(`UPDATE subscription_plans SET network_access_enabled = ?
		WHERE id IN (SELECT subscription_plan_id FROM user_subscriptions WHERE user_id = ?)`, granted, author).Error)
}

func storedBuilds(db *gorm.DB, hash string) []models.TemplateBuild {
	builds, _ := models.TemplateBuildsOf(db, hash)
	return builds
}

// waitForStoredBuilds waits for the background build requests to keep their
// answers: n stored builds.
func waitForStoredBuilds(t *testing.T, db *gorm.DB, n int64) {
	t.Helper()
	require.Eventually(t, func() bool {
		var stored int64
		db.Model(&models.TemplateBuild{}).Count(&stored)
		return stored == n
	}, 5*time.Second, 20*time.Millisecond)
}

// turnPrebuildOn saves prebuild on through the template route, and waits
// for the build answers to be kept.
func turnPrebuildOn(t *testing.T, db *gorm.DB, teacher string, template models.MachineTemplate) *gin.Engine {
	t.Helper()
	r := machineTemplateRouter(t, db, teacher, []string{"member"})
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"prebuild": true}).Code)
	waitForStoredBuilds(t, db, 1)
	return r
}

func TestTemplateBuild_PrebuildSaved_EveryConnectedBackendAsked(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)

	turnPrebuildOn(t, db, teacher, template)

	requests := fake.requested()
	require.Len(t, requests, 1, "b2 is not connected")
	assert.Equal(t, "b1", requests[0].Backend)
	assert.Equal(t, template.RecipeHash, requests[0].Hash)
	assert.Equal(t, models.TemplateBuildBuilding, storedBuilds(db, template.RecipeHash)[0].Status)
}

func TestTemplateBuild_PrebuildSaved_AsksForTheMachineARunGets(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)

	turnPrebuildOn(t, db, teacher, template)

	request := fake.requested()[0]
	assert.Equal(t, "debian-12", request.Distribution)
	assert.Equal(t, "s", request.Size, "sized as a session is: lowercase")
	assert.Equal(t, map[string]bool{"network": true}, request.Features, "the build gets its build features")
	assert.Equal(t, asRun("apt-get install -y nginx"), request.Script, "as a run executes it")
}

func TestTemplateBuild_PrebuildSaved_TemplateShowsItsBuilds(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	r := turnPrebuildOn(t, db, teacher, template)

	w := callTemplates(t, r, http.MethodGet, "/machine-templates/"+template.ID.String(), nil)
	var answer buildsAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	require.Len(t, answer.Builds, 1)
	assert.Equal(t, "b1", answer.Builds[0].Backend)
	assert.Equal(t, "building", answer.Builds[0].Status)
}

// A tt-backend older than template builds answers the route with 404: the
// save still succeeds, the build says why there is none, runs go on uncached.
func TestTemplateBuild_TerminalServerWithoutBuilds_Unsupported(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	fake.withoutBuildRoutes = true
	teacher, template := prebuildableTemplate(t, db)

	turnPrebuildOn(t, db, teacher, template)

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

func templateBuildsRouter(t *testing.T, db *gorm.DB, userID string, roles []string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
		c.Next()
	})
	r.GET("/api/v1/machine-templates/:id/builds", scenarioController.NewMachineTemplateController(db).Builds)
	return r
}

type buildsAnswer struct {
	Builds []struct {
		Backend string `json:"backend"`
		Status  string `json:"status"`
		Message string `json:"message"`
		Output  string `json:"output"`
	} `json:"builds"`
}

// The editor refreshes the builds still running, and shows the author what
// the setup script printed.
func TestTemplateBuild_Refresh_AsksTheBackendAndShowsTheOutput(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	require.NoError(t, db.Model(&template).Update("prebuild", true).Error)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildBuilding, "Starting"))
	fake.status["b1/"+template.RecipeHash] = ttServices.TemplateBuildStatus{Hash: template.RecipeHash, Status: "ready", Message: "Template is ready", Output: "nginx installed"}

	w := callTemplates(t, templateBuildsRouter(t, db, teacher, []string{"member"}), http.MethodGet, "/machine-templates/"+template.ID.String()+"/builds", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var answer buildsAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	require.Len(t, answer.Builds, 1)
	assert.Equal(t, "ready", answer.Builds[0].Status)
	assert.Equal(t, "nginx installed", answer.Builds[0].Output)
	assert.Equal(t, models.TemplateBuildReady, storedBuilds(db, template.RecipeHash)[0].Status, "the refresh is kept")
}

// The output may print what the setup script holds: authors only.
func TestTemplateBuild_RefreshByAReaderWhoCannotManage_Forbidden(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	_, template := prebuildableTemplate(t, db)
	require.NoError(t, db.Model(&template).Updates(map[string]any{"is_public": true, "prebuild": true}).Error)
	reader, _ := seedTemplateAuthor(t, db, "teacher", true)

	w := callTemplates(t, templateBuildsRouter(t, db, reader, []string{"member"}), http.MethodGet, "/machine-templates/"+template.ID.String()+"/builds", nil)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

// A terminal server rolled back to one without template builds: the refresh
// says so rather than keep an old state.
func TestTemplateBuild_RefreshOnAServerWithoutBuilds_Unsupported(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	fake.withoutBuildRoutes = true
	teacher, template := prebuildableTemplate(t, db)
	require.NoError(t, db.Model(&template).Update("prebuild", true).Error)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildReady, ""))

	w := callTemplates(t, templateBuildsRouter(t, db, teacher, []string{"member"}), http.MethodGet, "/machine-templates/"+template.ID.String()+"/builds", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, models.TemplateBuildUnsupported, storedBuilds(db, template.RecipeHash)[0].Status)
}

// Turning builds on changes nothing labs run on: it needs no mode, freezes
// nothing, and asks for the builds.
func TestTemplateBuild_PrebuildOnlyEditOfATemplateInUse_SavedWithoutAMode(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	lab := makeScenario(t, db, "lab", teacher, template.OrganizationID, false)
	pointLabAt(t, db, lab, template.ID)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"prebuild": true})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var frozen int64
	db.Model(&models.MachineTemplate{}).Where("frozen_at IS NOT NULL").Count(&frozen)
	assert.Zero(t, frozen)
	assert.True(t, reloadTemplate(t, db, template.ID).Prebuild)
	waitForStoredBuilds(t, db, 1)
	require.Len(t, fake.requested(), 1)
}

// B6: the state a template's readers see carries tt-backend's own words,
// never its address.
func TestTemplateBuild_RefusedByTheTerminalServer_ItsReasonWithoutItsAddress(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	fake.refuseBuild = "size 's' is below the distribution's minimum"
	_, template := prebuildableTemplate(t, db)

	services.NewTemplateBuildService(db).RequestBuild(template, "b1")

	build := storedBuilds(db, template.RecipeHash)[0]
	assert.Equal(t, models.TemplateBuildError, build.Status)
	assert.Equal(t, "size 's' is below the distribution's minimum", build.Message)
	assert.NotContains(t, build.Message, "http")
}

func TestTemplateBuild_TerminalServerUnreachable_SaysSoWithoutItsAddress(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	t.Setenv("TERMINAL_TRAINER_URL", "http://127.0.0.1:1")
	_, template := prebuildableTemplate(t, db)

	services.NewTemplateBuildService(db).RequestBuild(template, "b1")

	build := storedBuilds(db, template.RecipeHash)[0]
	assert.Equal(t, models.TemplateBuildError, build.Status)
	assert.Equal(t, "The terminal server could not be reached", build.Message)
}

func TestTemplateBuild_RefreshWithPrebuildOff_Conflict(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildBuilding, "Starting"))

	w := callTemplates(t, templateBuildsRouter(t, db, teacher, []string{"member"}), http.MethodGet, "/machine-templates/"+template.ID.String()+"/builds", nil)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "prebuild is off")
	assert.Equal(t, models.TemplateBuildBuilding, storedBuilds(db, template.RecipeHash)[0].Status, "nothing refreshed")
}

// R2: a build runs with what the author's plan grants in the template's
// organization, as the author's own session would.
func TestTemplateBuild_FeatureTheAuthorsPlanRefuses_NotRequested(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	grantAuthorNetwork(t, db, teacher, false)
	template.RequiredFeatures = `["network"]`

	services.NewTemplateBuildService(db).RequestBuild(template, "b1")

	assert.Empty(t, fake.requested())
	build := storedBuilds(db, template.RecipeHash)[0]
	assert.Equal(t, models.TemplateBuildError, build.Status)
	assert.Contains(t, build.Message, "network")
}

// A machine with no setup script boots as fast as its copy would: nothing
// to build.
func TestTemplateBuild_PrebuildWithoutASetupScript_NothingAsked(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	require.NoError(t, db.Model(&template).Update("setup_script", "").Error)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(), map[string]any{"prebuild": true}).Code)
	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Never(t, func() bool { return len(fake.requested()) > 0 }, 200*time.Millisecond, 20*time.Millisecond)
}

// Another template of the same recipe may have builds: a template with
// prebuild off shows none.
func TestTemplateBuild_TemplateWithPrebuildOff_ShowsNoBuilds(t *testing.T) {
	db := freshTestDB(t)
	newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildReady, ""))

	w := callTemplates(t, machineTemplateRouter(t, db, teacher, []string{"member"}), http.MethodGet, "/machine-templates/"+template.ID.String(), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var answer buildsAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	assert.Empty(t, answer.Builds)
}

// A backend without the template's images has nothing to build from: the
// author reads that, not that a build was lost.
func TestTemplateBuild_BackendWithoutTheImage_SaysSo(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	_, template := prebuildableTemplate(t, db)
	require.NoError(t, models.ReplaceTemplateImages(db, template.ID, uuid.Nil, []models.ScenarioInstanceType{{InstanceType: "rocky-9"}}))
	template = withImages(t, reloadTemplate(t, db, template.ID))

	services.NewTemplateBuildService(db).RequestBuild(template, "b1")

	assert.Empty(t, fake.requested())
	build := storedBuilds(db, template.RecipeHash)[0]
	assert.Equal(t, models.TemplateBuildError, build.Status)
	assert.Equal(t, "This terminal server does not offer the template's images (rocky-9)", build.Message)
}

// Build features are the build's, closed before any learner gets the
// machine: like a session's, they are not gated by the plan.
func TestTemplateBuild_BuildFeaturesTheAuthorsPlanLacks_StillRequested(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	grantAuthorNetwork(t, db, teacher, false)

	services.NewTemplateBuildService(db).RequestBuild(template, "b1")

	require.Len(t, fake.requested(), 1)
	assert.Equal(t, map[string]bool{"network": true}, fake.requested()[0].Features)
}

// A public template is the platform's: administrators author it, so no
// author's plan bounds its build.
func TestTemplateBuild_PublicTemplate_NoAuthorPlanChecked(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	_, template := prebuildableTemplate(t, db)
	template.IsPublic, template.CreatedByID, template.OrganizationID = true, "", nil

	services.NewTemplateBuildService(db).RequestBuild(template, "b1")

	assert.Len(t, fake.requested(), 1)
}

// A build goes only where the template's runs may go: the backends the
// organization's policy allows.
func TestTemplateBuild_BackendOutsideTheOrganizationsPolicy_NotAsked(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	_, template := prebuildableTemplate(t, db)
	require.NoError(t, db.Model(&template).Update("prebuild", true).Error)
	require.NoError(t, db.Exec(`UPDATE organizations SET allowed_backends = ?, default_backend = ? WHERE id = ?`, `["b2"]`, "b2", *template.OrganizationID).Error)

	services.NewTemplateBuildService(db).RequestBuilds(template)
	services.NewTemplateBuildService(db).SweepBuilds()

	assert.Empty(t, fake.requested(), "b1 is connected but outside the policy; b2 is allowed but not connected")
	assert.Empty(t, storedBuilds(db, template.RecipeHash), "no row for a backend the template never runs on")
}

// Incus errors name the server's address: a template's readers never see it.
func TestTemplateBuild_TerminalServerFailure_NoAddressShown(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	fake.refuseBuild, fake.refuseStatus = "Get https://10.0.0.5:8443/1.0: connection refused", http.StatusInternalServerError
	_, template := prebuildableTemplate(t, db)

	services.NewTemplateBuildService(db).RequestBuild(template, "b1")

	assert.Equal(t, "The terminal server could not be reached", storedBuilds(db, template.RecipeHash)[0].Message)
}

func TestTemplateBuild_FailedBuildNamingAnAddress_AddressRedacted(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	teacher, template := prebuildableTemplate(t, db)
	require.NoError(t, db.Model(&template).Update("prebuild", true).Error)
	require.NoError(t, models.RecordTemplateBuild(db, template.RecipeHash, "b1", models.TemplateBuildBuilding, ""))
	fake.status["b1/"+template.RecipeHash] = ttServices.TemplateBuildStatus{Hash: template.RecipeHash, Status: "error",
		Message: "Failed to create the build", ErrorDetail: "Post \"https://10.0.0.5:8443/1.0/instances\": EOF"}

	callTemplates(t, templateBuildsRouter(t, db, teacher, []string{"member"}), http.MethodGet, "/machine-templates/"+template.ID.String()+"/builds", nil)

	message := storedBuilds(db, template.RecipeHash)[0].Message
	assert.NotContains(t, message, "10.0.0.5")
	assert.Contains(t, message, "Failed to create the build")
}

// An organization has at most services.MaxBuildingTemplatesPerOrg builds in
// progress: a build asked beyond waits for the sweep, which asks again once
// one has finished. Each build holds a server for up to 40 minutes.
func TestTemplateBuild_OrganizationAtItsBuildCap_RequestWaits(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	_, template := prebuildableTemplate(t, db)
	for i := range services.MaxBuildingTemplatesPerOrg {
		other := models.MachineTemplate{Name: "busy-" + uuid.NewString()[:8], OrganizationID: template.OrganizationID, RecipeHash: "busy-" + uuid.NewString()}
		require.NoError(t, db.Create(&other).Error)
		require.NoError(t, models.RecordTemplateBuild(db, other.RecipeHash, "b1", models.TemplateBuildBuilding, ""), i)
	}

	services.NewTemplateBuildService(db).RequestBuild(template, "b1")

	assert.Empty(t, fake.requested(), "no server is asked")
	assert.Empty(t, storedBuilds(db, template.RecipeHash), "nothing recorded: the sweep finds it missing and asks again")
}

// The build that waited is asked for by the sweep once the organization has
// room again.
func TestTemplateBuild_WaitingBuild_TheSweepAsksOnceThereIsRoom(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	_, template := prebuildableTemplate(t, db)
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", template.ID).Update("prebuild", true).Error)
	var busy []string
	for range services.MaxBuildingTemplatesPerOrg {
		other := models.MachineTemplate{Name: "busy-" + uuid.NewString()[:8], OrganizationID: template.OrganizationID, RecipeHash: "busy-" + uuid.NewString()}
		require.NoError(t, db.Create(&other).Error)
		require.NoError(t, models.RecordTemplateBuild(db, other.RecipeHash, "b1", models.TemplateBuildBuilding, ""))
		busy = append(busy, other.RecipeHash)
	}
	services.NewTemplateBuildService(db).RequestBuild(reloadTemplate(t, db, template.ID), "b1")
	require.Empty(t, fake.requested())

	require.NoError(t, db.Model(&models.TemplateBuild{}).Where("hash = ?", busy[0]).Update("status", models.TemplateBuildReady).Error)
	services.NewTemplateBuildService(db).SweepBuilds()

	requests := fake.requested()
	require.Len(t, requests, 1)
	assert.Equal(t, template.RecipeHash, requests[0].Hash)
}

// The cap counts templates being built, not backends: one recipe built on
// two servers is one build in progress.
func TestTemplateBuild_ARecipeBuiltOnSeveralBackendsCountsOnce(t *testing.T) {
	db := freshTestDB(t)
	fake := newFakeTemplateBuildTT(t)
	_, template := prebuildableTemplate(t, db)
	busy := models.MachineTemplate{Name: "busy-" + uuid.NewString()[:8], OrganizationID: template.OrganizationID, RecipeHash: "busy-" + uuid.NewString()}
	require.NoError(t, db.Create(&busy).Error)
	for _, backend := range []string{"b1", "b2"} {
		require.NoError(t, models.RecordTemplateBuild(db, busy.RecipeHash, backend, models.TemplateBuildBuilding, ""))
	}

	services.NewTemplateBuildService(db).RequestBuild(template, "b1")

	assert.Len(t, fake.requested(), 1, "room is left for a second template")
}
