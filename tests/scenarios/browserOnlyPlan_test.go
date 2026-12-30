package scenarios_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	configModels "soli/formations/src/configuration/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A browser-only plan's launch of a server lab is refused with a reason the
// launcher maps to its paid-plan offer, and starts nothing.
func TestLaunchScenario_BrowserOnlyPlan_ServerLabNeedsPaidPlan(t *testing.T) {
	db, userID, scenario, rec := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineIncus)

	w := launchWithBody(t, db, userID, map[string]any{"scenario_id": scenario.ID.String()})

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, "body=%s", w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "needs_paid_plan", body["reason"])
	assert.Equal(t, "personal", body["plan_source"], "the refusal says whose plan lacks the machine")
	assert.Equal(t, 0, rec.calls)
}

// Inside a team organization the refusal names the organization whose free
// plan lacks the machine: the learner's trainer provides machines there.
func TestLaunchScenario_FreePlanInATeamOrg_RefusalNamesTheOrganization(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineIncus)
	require.NoError(t, db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "PersistencePlan").
		Updates(map[string]any{"is_default_free": true, "price_amount": 0}).Error)
	orgID := createTestOrg(t, db, "trainer-owner")
	addOrgMember(t, db, orgID, userID, "member")

	w := launchWithBody(t, db, userID, map[string]any{"scenario_id": scenario.ID.String(), "organization_id": orgID.String()})

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, "body=%s", w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "needs_paid_plan", body["reason"])
	assert.Equal(t, "free", body["plan_source"])
	assert.Equal(t, "Test Org", body["plan_source_name"])
}

// A browser-only plan's launch of a By account lab from a browser that
// cannot run it is refused, offering another browser or a paid plan; it never
// starts a container instead.
func TestLaunchScenario_BrowserOnlyPlan_ByAccountLabNeedsPaidPlanOrDevice(t *testing.T) {
	db, userID, scenario, rec := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineByAccount)

	w := launchWithBody(t, db, userID, map[string]any{"scenario_id": scenario.ID.String(), "local_machine_unavailable": "browser"})

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, "body=%s", w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "needs_paid_plan_or_device", body["reason"])
	assert.Equal(t, 0, rec.calls)
}

// The card of a server lab on a browser-only plan shows it blocked, with the
// reason the launch gives.
func TestGetAvailableScenarios_BrowserOnlyPlan_ServerLabCardNeedsPaidPlan(t *testing.T) {
	db, userID, _, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineIncus)

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, false, got[0]["launchable"])
	assert.Equal(t, "needs_paid_plan", got[0]["block_reason"])
}

// A By account lab with an exam runs on a server with a paid plan: a free
// learner is offered that, not told the lab must be set to run on a server.
func TestGetAvailableScenarios_BrowserOnlyPlan_ByAccountLabWithAnExamNeedsPaidPlan(t *testing.T) {
	db, userID, scenario, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineByAccount)
	require.NoError(t, db.Create(&models.ScenarioStep{ScenarioID: scenario.ID, Order: 1, Title: "Final quiz",
		StepType: models.StepTypeQuiz, ShowImmediateFeedback: false}).Error)

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, false, got[0]["launchable"])
	assert.Equal(t, "needs_paid_plan", got[0]["block_reason"])
	assert.Equal(t, "none", got[0]["browser_fallback"], "a card blocked for another reason still says it")
}

// The card says where a run goes when the learner's browser cannot run its
// machine, so the page never decides it alone (services.BrowserFallback).
func TestGetAvailableScenarios_ByAccountLabOnAPlanWithServers_FallsBackToAServer(t *testing.T) {
	db, userID, _, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesByAccountDefault, models.ScenarioMachineByAccount)

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, "local", got[0]["machine"])
	assert.Equal(t, "server", got[0]["browser_fallback"])
}

func TestGetAvailableScenarios_ByAccountLabOnABrowserOnlyPlan_FallsBackToNothing(t *testing.T) {
	db, userID, _, _ := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineByAccount)

	got := cards(t, db, userID)

	require.Len(t, got, 1)
	assert.Equal(t, "local", got[0]["machine"])
	assert.Equal(t, "none", got[0]["browser_fallback"])
}

// The showcase lab's setting reaches the decision: a browser-only plan runs
// it on a server, and refuses the same lab without it.
func TestRunMachine_BrowserOnlyPlan_ReadsTheServerTrial(t *testing.T) {
	db := freshTestDB(t)
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachinesFeatureKey, Name: "x", Enabled: true}).Error)
	plan := &paymentModels.SubscriptionPlan{LocalMachines: paymentModels.LocalMachinesBrowserOnly}
	for trial, wantErr := range map[bool]error{true: nil, false: services.ErrNeedsPaidPlan} {
		lab := models.Scenario{Name: "trial-" + strconv.FormatBool(trial), Title: "Trial", CreatedByID: "author", Machine: models.ScenarioMachineIncus,
			ServerTrial: trial, Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "debian"})}
		require.NoError(t, db.Create(&lab).Error)

		got, err := services.ReadMachineSwitches(db).RunMachine(db, &lab, services.RunRequest{Plan: plan})

		if wantErr != nil {
			require.ErrorIs(t, err, wantErr)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, models.ScenarioMachineIncus, got.Machine)
	}
}

// Only a platform administrator makes a lab the showcase, and only through
// the seed: anyone else's import that asks for it is refused, whatever
// organization it goes to.
func TestSeedScenario_ServerTrialIsAdminsOnly(t *testing.T) {
	db := freshTestDB(t)
	seeder := services.NewScenarioSeedService(db)
	trial := true
	input := dto.SeedScenarioInput{Title: "Showcase", OsType: "deb", ServerTrial: &trial, Steps: []dto.SeedStepInput{{Title: "Step"}}}

	_, _, err := seeder.SeedScenario(input, "org-manager", []string{"member"}, nil)
	require.ErrorIs(t, err, services.ErrServerTrialIsAdmins)

	scenario, _, err := seeder.SeedScenario(input, "platform-admin", []string{"administrator"}, nil)
	require.NoError(t, err)
	assert.True(t, scenario.ServerTrial)
}

// An organization's import that asks for the showcase setting answers 403
// and stores nothing.
func TestOrgImportJSON_ServerTrial_Answers403(t *testing.T) {
	db := freshTestDB(t)
	author, orgID := seedLabAuthor(t, db)
	trial := true
	body, err := json.Marshal(dto.SeedScenarioInput{Title: "Org Showcase", OsType: "deb", ServerTrial: &trial, Steps: []dto.SeedStepInput{{Title: "Step"}}})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/organizations/"+orgID.String()+"/scenarios/import-json", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	setupImportHardeningRouter(db, author).ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	var n int64
	require.NoError(t, db.Model(&models.Scenario{}).Where("title = ?", "Org Showcase").Count(&n).Error)
	assert.Zero(t, n)
}

// A server-trial run on a plan without network gets the inbound NIC: its
// exposed port has an address to reach, and the machine still opens no
// connection (tt-backend's feature inbound).
func TestLaunchScenario_ServerTrialWithoutNetwork_AsksForTheInboundNIC(t *testing.T) {
	db, userID, scenario, rec := localLaunchFixture(t, true, paymentModels.LocalMachinesBrowserOnly, models.ScenarioMachineIncus)
	require.NoError(t, db.Model(scenario).Update("server_trial", true).Error)

	w := launchWithBody(t, db, userID, map[string]any{"scenario_id": scenario.ID.String()})

	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	rec.mu.Lock()
	defer rec.mu.Unlock()
	features, _ := rec.gotBody["features"].(map[string]any)
	assert.Equal(t, true, features["inbound"], "body=%v", rec.gotBody)
	assert.NotEqual(t, true, features["network"])
}
