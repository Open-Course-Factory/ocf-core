package scenarios_test

// POST /machine-templates/:id/test-boot starts a terminal of the template for
// its author, on the author's plan, through the path every lab run takes.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

func testBoot(t *testing.T, db *gorm.DB, userID string, templateID string) *httptest.ResponseRecorder {
	t.Helper()
	return testBootOn(t, db, userID, templateID, "")
}

func testBootOn(t *testing.T, db *gorm.DB, userID, templateID, backend string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	router.POST("/api/v1/machine-templates/:id/test-boot", scenarioController.NewScenarioLaunchController(db).TestBootMachineTemplate)
	target := "/api/v1/machine-templates/" + templateID + "/test-boot"
	if backend != "" {
		target += "?backend=" + backend
	}
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(nil))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestMachineTemplateTestBoot_Author_StartsTheMachine(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	seedPersistenceUserKey(t, db, teacher)
	template := models.MachineTemplate{Name: "router", Title: "Router", OrganizationID: &orgID, InstanceType: "S", OsType: "deb",
		Hostname: "edge", BuildFeatures: `["network"]`, InstanceKind: models.InstanceKindVM, Kind: models.MachineKindRouter,
		Disks: []models.MachineDisk{{Name: "raw", SizeGB: 2, Type: "block"}}}
	require.NoError(t, db.Create(&template).Error)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := testBoot(t, db, teacher, template.ID.String())
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var out struct {
		SessionID string `json:"terminal_session_id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, rec.created, out.SessionID, "the front opens this terminal")
	assert.Equal(t, "vm", rec.gotBody["instance_kind"])
	assert.Equal(t, "edge", rec.gotBody["hostname"])
	assert.NotNil(t, rec.gotBody["disks"])
	_, buildWindow := rec.gotBody["build_features"]
	assert.False(t, buildWindow, "no setup runs on a test boot, so nothing would close a build window")

	var terminal terminalModels.Terminal
	require.NoError(t, db.First(&terminal, "session_id = ?", out.SessionID).Error)
	assert.Equal(t, teacher, terminal.UserID, "the author's own terminal, on the author's plan")
}

func TestMachineTemplateTestBoot_WithoutTheRightToAuthor_ForbiddenAndNoMachine(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	seedPersistenceUserKey(t, db, teacher)
	template := makeTemplate(t, db, "router", &orgID, false)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := testBoot(t, db, teacher, template.ID.String())
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, rec.calls)
}

func TestMachineTemplateTestBoot_UnknownTemplate_NotFound(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, _ := seedTemplateAuthor(t, db, "teacher", true)

	assert.Equal(t, http.StatusNotFound, testBoot(t, db, teacher, "01a2457f-bd68-71db-a6da-9a3a62c8bfad").Code)
}

type testBootAnswer struct {
	SessionID     string `json:"terminal_session_id"`
	SetupOutput   string `json:"setup_output"`
	SetupExitCode *int   `json:"setup_exit_code"`
}

func testBootWithScript(t *testing.T, script string) (*gorm.DB, *persistenceRecorder, func() *httptest.ResponseRecorder) {
	t.Helper()
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	seedPersistenceUserKey(t, db, teacher)
	uid := 1000
	template := models.MachineTemplate{Name: "web", Title: "Web", OrganizationID: &orgID, InstanceType: "S", OsType: "deb",
		BuildFeatures: `["network"]`, SetupScript: script, SessionUser: &uid}
	require.NoError(t, db.Create(&template).Error)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)
	return db, rec, func() *httptest.ResponseRecorder { return testBoot(t, db, teacher, template.ID.String()) }
}

// A test boot shows the machine a lab run gets: the setup script runs as a
// run's does, and its output comes back beside the terminal.
func TestMachineTemplateTestBoot_RunsTheSetupScriptAsARunDoes(t *testing.T) {
	_, rec, boot := testBootWithScript(t, "#!/bin/bash\napt-get install -y nginx")
	rec.execAnswer = map[string]any{"exit_code": 0, "stdout": "nginx installed", "stderr": ""}

	w := boot()
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var out testBootAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.NotNil(t, out.SetupExitCode)
	assert.Equal(t, 0, *out.SetupExitCode)
	assert.Equal(t, "nginx installed", out.SetupOutput)

	require.Len(t, rec.execs, 1)
	assert.Equal(t, out.SessionID, rec.execs[0]["session_id"])
	assert.Equal(t, []any{"/bin/bash", "-c", "#!/bin/bash\n" + asRun("apt-get install -y nginx")}, rec.execs[0]["command"], "the run's interpreter and set -e")
	assert.Equal(t, map[string]any{"OCF_SESSION_USER": "1000"}, rec.execs[0]["env"])
	assert.NotNil(t, rec.gotBody["build_features"], "the build window opens for the script")
	assert.Equal(t, []string{out.SessionID}, rec.buildCompleted, "and closes after it")
}

func TestMachineTemplateTestBoot_FailingSetupScript_ExitStatusAndOutputShown(t *testing.T) {
	_, rec, boot := testBootWithScript(t, "apt-get install -y nope")
	rec.execAnswer = map[string]any{"exit_code": 100, "stdout": "Reading package lists...", "stderr": "E: Unable to locate package nope"}

	w := boot()
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var out testBootAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.NotNil(t, out.SetupExitCode)
	assert.Equal(t, 100, *out.SetupExitCode)
	assert.Equal(t, "Reading package lists...\nE: Unable to locate package nope", out.SetupOutput)
	assert.Len(t, rec.buildCompleted, 1, "the window closes on a failure too")
}

func TestMachineTemplateTestBoot_NoSetupScript_NothingRun(t *testing.T) {
	_, rec, boot := testBootWithScript(t, "")

	w := boot()
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var out testBootAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Nil(t, out.SetupExitCode)
	assert.Empty(t, rec.execs)
}

// A backend outside the caller's policy gets the launch's answer: 403, and
// no machine.
func TestMachineTemplateTestBoot_BackendNotAllowed_ForbiddenAndNoMachine(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	seedPersistenceUserKey(t, db, teacher)
	template := makeTemplate(t, db, "router", &orgID, false)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := testBootOn(t, db, teacher, template.ID.String(), "no-such-backend")
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "backend not allowed")
	assert.Zero(t, rec.calls)
}
