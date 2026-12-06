package scenarios_test

// POST /machine-templates/:id/test-boot starts a terminal of the template for
// its author, on the author's plan, through the path every lab run takes.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())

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

// templateBootAnswer is a template boot's status, as GET .../boots/:bootId
// answers it.
type templateBootAnswer struct {
	BootID         string `json:"boot_id"`
	Status         string `json:"status"`
	ElapsedSeconds *int   `json:"elapsed_seconds"`
	SessionID      string `json:"terminal_session_id"`
	SetupOutput    string `json:"setup_output"`
	SetupExitCode  *int   `json:"setup_exit_code"`
	SetupFromBuild bool   `json:"setup_from_build"`
}

func templateBootStatus(t *testing.T, db *gorm.DB, userID, templateID, bootID string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
		c.Next()
	})
	router.GET("/api/v1/machine-templates/:id/boots/:bootId", scenarioController.NewScenarioLaunchController(db).GetMachineTemplateBoot)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/machine-templates/"+templateID+"/boots/"+bootID, nil))
	return w
}

// awaitTemplateBoot reads the boot a 202 started until its setup is over,
// as the front polls it, and answers its last status.
func awaitTemplateBoot(t *testing.T, db *gorm.DB, userID, templateID string, started *httptest.ResponseRecorder) templateBootAnswer {
	t.Helper()
	require.Equal(t, http.StatusAccepted, started.Code, started.Body.String())
	var accepted struct {
		BootID string `json:"boot_id"`
	}
	require.NoError(t, json.Unmarshal(started.Body.Bytes(), &accepted))
	require.NotEmpty(t, accepted.BootID)
	var out templateBootAnswer
	require.Eventually(t, func() bool {
		w := templateBootStatus(t, db, userID, templateID, accepted.BootID)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			return false
		}
		return out.Status != models.MachineTemplateBootRunningSetup
	}, 5*time.Second, 10*time.Millisecond)
	return out
}

func testBootWithScript(t *testing.T, script string) (*gorm.DB, *persistenceRecorder, func() templateBootAnswer) {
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
	return db, rec, func() templateBootAnswer {
		return awaitTemplateBoot(t, db, teacher, template.ID.String(), testBoot(t, db, teacher, template.ID.String()))
	}
}

// A test boot shows the machine a lab run gets: the setup script runs as a
// run's does, and its output comes back beside the terminal.
func TestMachineTemplateTestBoot_RunsTheSetupScriptAsARunDoes(t *testing.T) {
	_, rec, boot := testBootWithScript(t, "#!/bin/bash\napt-get install -y nginx")
	rec.execAnswer = map[string]any{"exit_code": 0, "stdout": "nginx installed", "stderr": ""}

	out := boot()
	assert.Equal(t, models.MachineTemplateBootReady, out.Status)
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

	out := boot()
	assert.Equal(t, models.MachineTemplateBootReady, out.Status, "the script ran through to its exit status")
	require.NotNil(t, out.SetupExitCode)
	assert.Equal(t, 100, *out.SetupExitCode)
	assert.Equal(t, "Reading package lists...\nE: Unable to locate package nope", out.SetupOutput)
	assert.Len(t, rec.buildCompleted, 1, "the window closes on a failure too")
}

func TestMachineTemplateTestBoot_NoSetupScript_NothingRun(t *testing.T) {
	_, rec, boot := testBootWithScript(t, "")

	out := boot()
	assert.Equal(t, models.MachineTemplateBootReady, out.Status)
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

// A boot's setup output is the template author's: one who neither started it
// nor may author the template does not learn it exists.
func TestMachineTemplateBoot_ReadByStarterAndAuthorsOnly(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	starter, orgID := seedTemplateAuthor(t, db, "teacher", true)
	coAuthor := seedTemplateAuthorIn(t, db, orgID, "teacher", true)
	learner := seedTemplateAuthorIn(t, db, orgID, "member", true)
	template := makeTemplate(t, db, "router", &orgID, false)
	boot := models.MachineTemplateBoot{MachineTemplateID: template.ID, UserID: starter, TerminalSessionID: "term-1",
		Status: models.MachineTemplateBootRunningSetup}
	require.NoError(t, db.Create(&boot).Error)

	assert.Equal(t, http.StatusOK, templateBootStatus(t, db, starter, template.ID.String(), boot.ID.String()).Code)
	assert.Equal(t, http.StatusOK, templateBootStatus(t, db, coAuthor, template.ID.String(), boot.ID.String()).Code)
	assert.Equal(t, http.StatusNotFound, templateBootStatus(t, db, learner, template.ID.String(), boot.ID.String()).Code)
	other := makeTemplate(t, db, "other", &orgID, false)
	assert.Equal(t, http.StatusNotFound, templateBootStatus(t, db, starter, other.ID.String(), boot.ID.String()).Code,
		"a boot is read under its own template only")
}

// A restart of the API mid-setup leaves no goroutine on the boot: the sweep
// writes it off once no setup can still be running, so the front stops
// waiting, and leaves alone the setups that may still be.
func TestFailStalledTemplateBoots_OnlyBootsNoSetupCanStillBeRunning(t *testing.T) {
	db := freshTestDB(t)
	stalled := models.MachineTemplateBoot{MachineTemplateID: uuid.New(), UserID: "u1", TerminalSessionID: "term-1", Status: models.MachineTemplateBootRunningSetup}
	running := models.MachineTemplateBoot{MachineTemplateID: uuid.New(), UserID: "u1", TerminalSessionID: "term-2", Status: models.MachineTemplateBootRunningSetup}
	require.NoError(t, db.Create(&stalled).Error)
	require.NoError(t, db.Create(&running).Error)
	require.NoError(t, db.Model(&stalled).UpdateColumn("updated_at", time.Now().Add(-8*time.Minute)).Error)

	failed, err := services.FailStalledTemplateBoots(db)
	require.NoError(t, err)
	assert.EqualValues(t, 1, failed)

	require.NoError(t, db.First(&stalled, "id = ?", stalled.ID).Error)
	assert.Equal(t, models.MachineTemplateBootFailed, stalled.Status)
	require.NotNil(t, stalled.SetupExitCode)
	assert.Equal(t, -1, *stalled.SetupExitCode, "the front shows the setup failure it shows for a script that could not run")
	require.NoError(t, db.First(&running, "id = ?", running.ID).Error)
	assert.Equal(t, models.MachineTemplateBootRunningSetup, running.Status)
}
