package scenarios_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	paymentMiddleware "soli/formations/src/payment/middleware"
	scenarioController "soli/formations/src/scenarios/routes"
)

type startOption struct {
	TemplateID string `json:"template_id"`
	SizeKey    string `json:"size_key"`
	Size       struct {
		Name    string `json:"name"`
		CPUMcpu int    `json:"cpu_mcpu"`
		Memory  string `json:"memory"`
	} `json:"size"`
	Allowed  bool   `json:"allowed"`
	Reason   string `json:"reason"`
	Features []struct {
		Key     string `json:"key"`
		Allowed bool   `json:"allowed"`
		Reason  string `json:"reason"`
	} `json:"features"`
}

// templateStartOptions calls the route through the plan chain production
// puts in front of it.
func templateStartOptions(t *testing.T, db *gorm.DB, userID, orgID string) []startOption {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	identify := func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", []string{"member"})
		c.Next()
	}
	router.GET("/api/v1/machine-templates/start-options", paymentMiddleware.WithPlanChain(
		db, entityManagementInterfaces.PlanRequirement{OrgContext: true, RequirePlan: true},
		[]gin.HandlerFunc{identify},
		scenarioController.NewScenarioLaunchController(db).MachineTemplateStartOptions,
	)...)
	target := "/api/v1/machine-templates/start-options"
	if orgID != "" {
		target += "?organization_id=" + orgID
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	options := []startOption{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &options))
	return options
}

func optionTemplateIDs(options []startOption) []string {
	ids := []string{}
	for _, option := range options {
		ids = append(ids, option.TemplateID)
	}
	return ids
}

func TestMachineTemplateStartOptions_WhatEachCallerMayStart(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true)
	learner := seedTemplateAuthorIn(t, db, orgID, "member", true)
	own := makeTemplate(t, db, "org-router", &orgID, false)
	public := makeTemplate(t, db, "shared-debian", nil, true)
	ttSrv, _ := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	assert.ElementsMatch(t, []string{own.ID.String(), public.ID.String()}, optionTemplateIDs(templateStartOptions(t, db, author, orgID.String())))
	learnerOptions := templateStartOptions(t, db, learner, orgID.String())
	assert.ElementsMatch(t, []string{public.ID.String()}, optionTemplateIDs(learnerOptions))

	require.Len(t, learnerOptions, 1)
	option := learnerOptions[0]
	assert.True(t, option.Allowed, option.Reason)
	assert.Equal(t, "S", option.SizeKey, "the size a start resolves, the catalog's key")
	assert.Equal(t, "Small", option.Size.Name)
	assert.Equal(t, "512MiB", option.Size.Memory)
	assert.NotNil(t, option.Features)
}

func TestMachineTemplateStartOptions_SwitchOff_None(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, false)
	learner, orgID := seedTemplateAuthor(t, db, "member", true)
	makeTemplate(t, db, "shared-debian", nil, true)
	ttSrv, _ := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	assert.Empty(t, templateStartOptions(t, db, learner, orgID.String()))
}
