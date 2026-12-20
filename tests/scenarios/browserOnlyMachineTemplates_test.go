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

// A template runs on a distribution: on a browser-only plan that lists it in
// its trial distributions, the template is offered as its blank machine is.
func TestMachineTemplateStartOptions_BrowserOnlyPlan_TemplateOfATrialDistributionAllowed(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	makeBrowserOnly(t, db)
	require.NoError(t, db.Model(&paymentModels.SubscriptionPlan{}).Where("1 = 1").Update("trial_distributions", `["ubuntu"]`).Error)
	template := makeTemplate(t, db, "client", nil, true)
	ttSrv, _ := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	options := templateStartOptions(t, db, learner, orgID.String())

	require.Len(t, options, 1)
	assert.Equal(t, template.ID.String(), options[0].TemplateID)
	assert.True(t, options[0].Allowed, options[0].Reason)
}

func TestMachineTemplateStartSession_BrowserOnlyPlan_TemplateOfATrialDistributionStarts(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	learner, orgID := seedTemplateAuthor(t, db, "member", false)
	makeBrowserOnly(t, db)
	require.NoError(t, db.Model(&paymentModels.SubscriptionPlan{}).Where("1 = 1").Update("trial_distributions", `["ubuntu"]`).Error)
	seedPersistenceUserKey(t, db, learner)
	template := makeTemplate(t, db, "client", nil, true)
	ttSrv, rec := newPersistenceTTBackend(t)
	configureTTServerForPersistence(t, ttSrv.URL)

	w := startTemplateSession(t, db, learner, template.ID.String(), map[string]any{"organization_id": orgID.String()})

	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.Equal(t, 1, rec.calls, "the machine is started")
}
