package scenarios_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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

func TestMachineTemplateStartSession_LearnerOfTheOrg_StartsTheTemplatesMachine(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	seedPersistenceUserKey(t, db, learner)
	template := models.MachineTemplate{Name: "router", Title: "Router", OrganizationID: &orgID, InstanceType: "S", OsType: "deb",
		Hostname: "edge", InstanceKind: models.InstanceKindVM, Kind: models.MachineKindRouter}
	require.NoError(t, db.Create(&template).Error)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String()})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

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
			learner, orgID := seedTemplateAuthor(t, db, "member", false)
			seedPersistenceUserKey(t, db, learner)
			template := tc.template(orgID, createTestOrg(t, db, "other"))
			template.InstanceType, template.Kind, template.InstanceKind = "S", models.MachineKindServer, models.InstanceKindContainer
			require.NoError(t, db.Create(&template).Error)
			ttSrv, rec := newPersistenceTTBackend(t)
			configureTTServerForPersistence(t, ttSrv.URL)

			w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String()})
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
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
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
