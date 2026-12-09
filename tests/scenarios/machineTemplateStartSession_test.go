package scenarios_test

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

	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	paymentMiddleware "soli/formations/src/payment/middleware"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

// startTemplateSession calls the route through the plan chain production
// puts in front of it.
func startTemplateSession(t *testing.T, db *gorm.DB, userID, templateID string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	identify := func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
		c.Next()
	}
	router.POST("/api/v1/machine-templates/:id/start-session", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{identify},
		scenarioController.NewScenarioLaunchController(db).StartMachineTemplateSession,
	)...)
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/machine-templates/"+templateID+"/start-session", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

type templateSessionAnswer struct {
	SessionID  string `json:"session_id"`
	ConsoleURL string `json:"console_url"`
	Status     string `json:"status"`
}

func TestMachineTemplateStartSession_AuthorOfTheOrg_StartsItsLibraryTemplate(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "teacher", true)
	seedPersistenceUserKey(t, db, learner)
	template := models.MachineTemplate{Name: "router", Title: "Router", OrganizationID: &orgID, InstanceType: "S", OsType: "deb",
		Hostname: "edge", InstanceKind: models.InstanceKindVM, Kind: models.MachineKindRouter}
	require.NoError(t, db.Create(&template).Error)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String()})
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())

	var out templateSessionAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, rec.created, out.SessionID)
	assert.Equal(t, "vm", rec.gotBody["instance_kind"])
	assert.Equal(t, "edge", rec.gotBody["hostname"])
	assert.Equal(t, "Router", rec.gotBody["name"], "the template's title, no prefix")

	var terminal terminalModels.Terminal
	require.NoError(t, db.First(&terminal, "session_id = ?", out.SessionID).Error)
	assert.Equal(t, learner, terminal.UserID)
	require.NotNil(t, terminal.OrganizationID)
	assert.Equal(t, orgID, *terminal.OrganizationID, "filed under the organization it was started in")
}

func TestMachineTemplateStartSession_TemplateNoSessionMayStartThere_NotFoundAndNoMachine(t *testing.T) {
	cases := []struct {
		name     string
		template func(orgID uuid.UUID, otherOrg uuid.UUID) models.MachineTemplate
	}{
		{"a lab's own template", func(orgID, _ uuid.UUID) models.MachineTemplate {
			return models.MachineTemplate{Name: "lab-web", OrganizationID: &orgID, LabOwned: true}
		}},
		{"a frozen copy", func(orgID, _ uuid.UUID) models.MachineTemplate {
			frozenAt := time.Now()
			return models.MachineTemplate{Name: "frozen-web", OrganizationID: &orgID, FrozenAt: &frozenAt}
		}},
		{"another organization's template", func(_, otherOrg uuid.UUID) models.MachineTemplate {
			return models.MachineTemplate{Name: "their-router", OrganizationID: &otherOrg}
		}},
		{"a platform template that is not public", func(_, _ uuid.UUID) models.MachineTemplate {
			return models.MachineTemplate{Name: "platform-only"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := freshTestDB(t)
			switchMachineTemplates(t, db, true)
			author, orgID := seedTemplateAuthor(t, db, "teacher", true)
			seedPersistenceUserKey(t, db, author)
			template := tc.template(orgID, createTestOrg(t, db, "other"))
			template.InstanceType, template.Kind, template.InstanceKind = "S", models.MachineKindServer, models.InstanceKindContainer
			require.NoError(t, db.Create(&template).Error)
			ttSrv, rec := newPersistenceTTBackend(t)
			configureTTServerForPersistence(t, ttSrv.URL)

			w := startTemplateSession(t, db, author, template.ID.String(), map[string]any{"organization_id": orgID.String()})
			assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
			assert.Zero(t, rec.calls)
		})
	}
}

func TestMachineTemplateStartSession_PublicTemplate_StartsInAnyOrganization(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	seedPersistenceUserKey(t, db, learner)
	template := makeTemplate(t, db, "debian", nil, true)
	ttSrv, _ := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String()})
	assert.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
}

func TestMachineTemplateStartSession_SwitchOff_ForbiddenAndNoMachine(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, false)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	seedPersistenceUserKey(t, db, learner)
	template := makeTemplate(t, db, "router", &orgID, false)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String()})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, rec.calls)
}

func TestMachineTemplateStartSession_SetupScriptRunsAsATestBootRunsIt(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "teacher", true)
	seedPersistenceUserKey(t, db, learner)
	template := models.MachineTemplate{Name: "web", Title: "Web", OrganizationID: &orgID, InstanceType: "S", OsType: "deb",
		BuildFeatures: `["network"]`, SetupScript: "#!/bin/bash\napt-get install -y nginx"}
	require.NoError(t, db.Create(&template).Error)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String(), "name": "  My nginx  "})
	var out templateSessionAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	boot := awaitTemplateBoot(t, db, learner, template.ID.String(), w)
	assert.Equal(t, out.SessionID, boot.SessionID)

	assert.Equal(t, "My nginx", rec.gotBody["name"])
	require.Len(t, rec.execs, 1)
	assert.Equal(t, out.SessionID, rec.execs[0]["session_id"])
	assert.Equal(t, []any{"/bin/bash", "-c", "#!/bin/bash\n" + asRun("apt-get install -y nginx")}, rec.execs[0]["command"])
	assert.NotNil(t, rec.gotBody["build_features"], "the build window opens for the script")
	assert.Equal(t, []string{out.SessionID}, rec.buildCompleted, "and closes after it")
}

func TestMachineTemplateStartSession_NotAMemberOfTheOrganization_ForbiddenAndNoMachine(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	outsider, _ := seedTemplateAuthor(t, db, "member", false)
	seedPersistenceUserKey(t, db, outsider)
	_, orgID := seedTemplateAuthor(t, db, "owner", false)
	template := makeTemplate(t, db, "router", &orgID, false)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, outsider, template.ID.String(), map[string]any{"organization_id": orgID.String()})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, rec.calls)
}

// The budget the composed session path checks, with the same structured 403.
func TestMachineTemplateStartSession_BudgetExhausted_StructuredForbidden(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	userID := "template-budget-user"
	seedBudgetExhaustedUser(t, db, userID, "unused-lab")
	template := models.MachineTemplate{Name: "big", Title: "Big", IsPublic: true, InstanceType: "M", OsType: "deb"}
	require.NoError(t, db.Create(&template).Error)
	ttSrv := newLaunchTTBackend(t, 8.0, 25.0)
	configureTTServerForLaunch(t, ttSrv.URL)

	w := startTemplateSession(t, db, userID, template.ID.String(), nil)
	assertStructuredBudget403(t, w.Code, w.Body.String())
}

func TestMachineTemplateStartSession_PastDueBeyondGrace_PaymentRequired(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	userID := "template-dunning-user"
	seedPastDuePlan(t, db, userID)
	seedUserTTKey(t, db, userID)
	template := models.MachineTemplate{Name: "small", Title: "Small", IsPublic: true, InstanceType: "M", OsType: "deb"}
	require.NoError(t, db.Create(&template).Error)
	ttSrv := newLaunchTTBackend(t, 8.0, 25.0)
	configureTTServerForLaunch(t, ttSrv.URL)

	w := startTemplateSession(t, db, userID, template.ID.String(), nil)
	assert.Equal(t, http.StatusPaymentRequired, w.Code, w.Body.String())
}

// A library template's disk is the starting state of the labs running on it,
// so one who does not author templates in the organization starts public
// templates only.
func TestMachineTemplateStartSession_LearnerOnTheirOrgsTemplate_NotFoundAndNoMachine(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", true)
	seedPersistenceUserKey(t, db, learner)
	template := makeTemplate(t, db, "exam-machine", &orgID, false)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String()})
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Zero(t, rec.calls)
}

// The machine is up even when its setup failed: the answer says so, as a
// test boot's does, for the front to tell the learner.
func TestMachineTemplateStartSession_FailingSetup_SessionAndSetupResultAnswered(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	seedPersistenceUserKey(t, db, author)
	template := models.MachineTemplate{Name: "web", Title: "Web", OrganizationID: &orgID, InstanceType: "S", OsType: "deb",
		SetupScript: "apt-get install -y nope"}
	require.NoError(t, db.Create(&template).Error)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)
	rec.execAnswer = map[string]any{"exit_code": 100, "stdout": "Reading package lists...", "stderr": "E: Unable to locate package nope"}

	w := startTemplateSession(t, db, author, template.ID.String(), map[string]any{"organization_id": orgID.String()})
	var started templateSessionAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &started))
	assert.Equal(t, rec.created, started.SessionID, "the session answers before its setup is over")
	out := awaitTemplateBoot(t, db, author, template.ID.String(), w)
	assert.Equal(t, models.MachineTemplateBootReady, out.Status)
	require.NotNil(t, out.SetupExitCode)
	assert.Equal(t, 100, *out.SetupExitCode)
	assert.Equal(t, "Reading package lists...\nE: Unable to locate package nope", out.SetupOutput)
	assert.False(t, out.SetupFromBuild)
}

// The session's row keeps which template, and which version of it, the
// learner had: an edit applied to every lab later keeps the template's id but
// not its recipe, and must not rewrite that record.
func TestMachineTemplateStartSession_RecordsTheTemplateAndItsRecipeHash(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	seedPersistenceUserKey(t, db, author)
	template := models.MachineTemplate{Name: "web", Title: "Web", OrganizationID: &orgID, InstanceType: "S", OsType: "deb"}
	require.NoError(t, db.Create(&template).Error)
	ttSrv, _ := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, author, template.ID.String(), map[string]any{"organization_id": orgID.String()})
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var out templateSessionAnswer
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))

	startedOn := reloadTemplate(t, db, template.ID).RecipeHash
	require.NotEmpty(t, startedOn)
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id = ?", template.ID).Update("setup_script", "echo v2").Error)
	require.NoError(t, models.RefreshRecipeHash(db, template.ID))
	require.NotEqual(t, startedOn, reloadTemplate(t, db, template.ID).RecipeHash)

	var terminal terminalModels.Terminal
	require.NoError(t, db.First(&terminal, "session_id = ?", out.SessionID).Error)
	require.NotNil(t, terminal.MachineTemplateID)
	assert.Equal(t, template.ID, *terminal.MachineTemplateID)
	assert.Equal(t, startedOn, terminal.MachineTemplateRecipeHash)
}
