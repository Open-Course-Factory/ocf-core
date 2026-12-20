package scenarios_test

// A browser-only plan (the free plan) gives no machine on the servers outside
// the showcase lab: the machines menu refuses its templates with
// needs_paid_plan, on start as on the start options.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
)

// makeBrowserOnly sets every plan of the test database to browser only.
func makeBrowserOnly(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Model(&paymentModels.SubscriptionPlan{}).Where("1 = 1").
		Update("local_machines", paymentModels.LocalMachinesBrowserOnly).Error)
}

func TestMachineTemplateStartSession_BrowserOnlyPlan_NeedsPaidPlanAndNoMachine(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	makeBrowserOnly(t, db)
	seedPersistenceUserKey(t, db, learner)
	template := makeTemplate(t, db, "debian", nil, true)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String()})

	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "needs_paid_plan", body["reason"])
	assert.Zero(t, rec.calls, "no machine is started")
}

func TestMachineTemplateStartOptions_BrowserOnlyPlan_EveryTemplateNeedsPaidPlan(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	makeBrowserOnly(t, db)
	template := makeTemplate(t, db, "debian", nil, true)
	ttSrv, _ := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	options := templateStartOptions(t, db, learner, orgID.String())

	require.Len(t, options, 1)
	assert.Equal(t, template.ID.String(), options[0].TemplateID)
	assert.False(t, options[0].Allowed)
	assert.Equal(t, "needs_paid_plan", options[0].Reason)
}

// The machines menu's showcase (MachineTemplate.ServerTrial) starts on a server
// for a browser-only plan, as the showcase lab does.
func TestMachineTemplateStartSession_BrowserOnlyPlan_ServerTrialTemplateStarts(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	makeBrowserOnly(t, db)
	seedPersistenceUserKey(t, db, learner)
	template := makeTemplate(t, db, "debian", nil, true)
	require.NoError(t, db.Model(&template).Update("server_trial", true).Error)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String()})

	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.Equal(t, 1, rec.calls, "the machine is started")
}

func TestMachineTemplateStartOptions_BrowserOnlyPlan_ServerTrialTemplateAllowed(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	makeBrowserOnly(t, db)
	showcase := makeTemplate(t, db, "alpine-client", nil, true)
	require.NoError(t, db.Model(&showcase).Update("server_trial", true).Error)
	other := makeTemplate(t, db, "debian", nil, true)
	ttSrv, _ := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	byTemplate := map[string]startOption{}
	for _, option := range templateStartOptions(t, db, learner, orgID.String()) {
		byTemplate[option.TemplateID] = option
	}

	assert.True(t, byTemplate[showcase.ID.String()].Allowed, byTemplate[showcase.ID.String()].Reason)
	assert.False(t, byTemplate[other.ID.String()].Allowed)
	assert.Equal(t, "needs_paid_plan", byTemplate[other.ID.String()].Reason)
}

// Making a template the machines menu's showcase is an administrator's call,
// as publishing it is.
func TestMachineTemplateServerTrial_OnlyAnAdministratorSetsIt(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", true)
	template := makeTemplate(t, db, "alpine-client", &orgID, false)
	r := machineTemplateRouter(t, db, teacher, []string{"member"})

	created := callTemplates(t, r, http.MethodPost, "/machine-templates", map[string]any{"name": "showcase", "title": "Showcase",
		"instance_type": "s", "organization_id": orgID, "server_trial": true})
	assert.Equal(t, http.StatusForbidden, created.Code, created.Body.String())
	assert.Equal(t, http.StatusForbidden, callTemplates(t, r, http.MethodPatch, "/machine-templates/"+template.ID.String(),
		map[string]any{"server_trial": true}).Code)
	assert.False(t, reloadTemplate(t, db, template.ID).ServerTrial)

	admin := machineTemplateRouter(t, db, "admin-1", []string{"administrator"})
	assert.Equal(t, http.StatusNoContent, callTemplates(t, admin, http.MethodPatch, "/machine-templates/"+template.ID.String(),
		map[string]any{"server_trial": true}).Code)
	assert.True(t, reloadTemplate(t, db, template.ID).ServerTrial)
}

// A copy of the showcase template (a lab's duplicate, a frozen version, a
// user's copy) is not the showcase: an administrator chooses that one.
func TestMachineTemplateServerTrial_ACopyNeverKeepsIt(t *testing.T) {
	showcase := models.MachineTemplate{Name: "alpine-client", ServerTrial: true, IsPublic: true}

	assert.False(t, showcase.MachineCopy().ServerTrial)
}
