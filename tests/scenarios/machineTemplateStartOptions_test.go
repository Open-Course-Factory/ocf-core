package scenarios_test

import (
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
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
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

// A desktop template promises what the platform does not show while its
// desktop switch is off: nobody is offered it, its own organization's
// authors and administrators included.
func TestStartableMachineTemplates_DesktopTemplatesFollowTheDesktopSwitch(t *testing.T) {
	for name, desktopOn := range map[string]bool{"desktop off": false, "desktop on": true} {
		t.Run(name, func(t *testing.T) {
			db := freshTestDB(t)
			switchMachineTemplates(t, db, true)
			setDesktopSwitches(t, db, true, desktopOn)
			author, orgID := seedTemplateAuthor(t, db, "teacher", true)
			want := []string{makeTemplate(t, db, "shared-debian", nil, true).ID.String()}
			shared := makeTemplate(t, db, "shared-desktop", nil, true)
			own := makeTemplate(t, db, "org-desktop", &orgID, false)
			require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id IN ?", []uuid.UUID{shared.ID, own.ID}).
				Update("machine_display", models.ScenarioMachineDisplayDesktop).Error)
			if desktopOn {
				want = append(want, shared.ID.String(), own.ID.String())
			}

			for caller, roles := range map[string][]string{author: {"member"}, "an-admin": {"administrator"}} {
				var ids []string
				require.NoError(t, scenarioHooks.StartableMachineTemplates(db, caller, roles, &orgID).Pluck("machine_templates.id", &ids).Error)
				assert.ElementsMatch(t, want, ids, "roles %v", roles)
			}
		})
	}
}

// serveCatalog answers the fake tt-backend's distributions and features
// with the test's own, counting the distribution reads.
func serveCatalog(rec *persistenceRecorder, distribution map[string]any, features []map[string]any) *int {
	distributionReads := 0
	rec.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/1.0/distributions":
			distributionReads++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{distribution})
			return true
		case "/1.0/features":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(features)
			return true
		}
		return false
	}
	return &distributionReads
}

func TestMachineTemplateStartOptions_RefusalsAsAStartRefuses(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedTemplateAuthor(t, db, "teacher", true) // plan without network, 1024 MiB
	tooSmall := models.MachineTemplate{Name: "tiny", OrganizationID: &orgID, InstanceType: "XS",
		CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "ubuntu"}}}
	online := models.MachineTemplate{Name: "online", OrganizationID: &orgID, InstanceType: "S", RequiredFeatures: `["network"]`}
	fits := models.MachineTemplate{Name: "fits", OrganizationID: &orgID, InstanceType: "S"}
	for _, template := range []*models.MachineTemplate{&tooSmall, &online, &fits} {
		require.NoError(t, db.Create(template).Error)
	}
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)
	distributionReads := serveCatalog(rec,
		map[string]any{"name": "ubuntu", "prefix": "ubu", "os_type": "deb", "min_size_key": "S", "default_size_key": "S", "supported_features": []string{"network"}},
		[]map[string]any{{"key": "network", "name": "Network"}})

	byTemplate := map[string]startOption{}
	for _, option := range templateStartOptions(t, db, author, orgID.String()) {
		byTemplate[option.TemplateID] = option
	}
	assert.Equal(t, "min_size", byTemplate[tooSmall.ID.String()].Reason)
	assert.False(t, byTemplate[tooSmall.ID.String()].Allowed)
	assert.Equal(t, "plan_disabled", byTemplate[online.ID.String()].Reason)
	require.Len(t, byTemplate[online.ID.String()].Features, 1)
	assert.Equal(t, "network", byTemplate[online.ID.String()].Features[0].Key)
	assert.False(t, byTemplate[online.ID.String()].Features[0].Allowed)
	assert.True(t, byTemplate[fits.ID.String()].Allowed, byTemplate[fits.ID.String()].Reason)
	assert.Equal(t, 1, *distributionReads, "one read of the backend's catalog for the whole list")
}

func TestMachineTemplateStartOptions_BudgetExhausted(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	userID := "template-options-budget-user"
	seedBudgetExhaustedUser(t, db, userID, "unused-lab") // 256 MiB
	big := makeTemplate(t, db, "big", nil, true)
	require.NoError(t, db.Model(&big).Update("instance_type", "M").Error)
	ttSrv, _ := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	options := templateStartOptions(t, db, userID, "")
	require.Len(t, options, 1)
	assert.False(t, options[0].Allowed)
	assert.Contains(t, []string{"budget_exhausted", "size_over_plan"}, options[0].Reason)
}
