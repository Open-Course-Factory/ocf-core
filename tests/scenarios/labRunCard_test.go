package scenarios_test

// The catalogue card of a lab run is judged as its launch is: the same
// refusals, the whole run's budget.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	"soli/formations/src/scenarios/models"
	scenarioController "soli/formations/src/scenarios/routes"
	"soli/formations/src/scenarios/services"
)

// labCard is the lab's card in the learner's catalogue.
func (f labRunFixture) labCard(t *testing.T) map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("userId", f.learner); c.Set("userRoles", []string{"member"}); c.Next() })
	router.GET("/api/v1/scenario-sessions/available", paymentMiddleware.InjectOrgContext(),
		paymentMiddleware.InjectEffectivePlan(paymentServices.NewEffectivePlanService(f.db)),
		scenarioController.NewScenarioLaunchController(f.db).GetAvailableScenarios)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/scenario-sessions/available", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var cards []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cards))
	for _, card := range cards {
		if card["id"] == f.lab.ID.String() {
			return card
		}
	}
	t.Fatalf("no card for the lab")
	return nil
}

func TestLabRunCard_SaysWhatTheLaunchWouldRefuse(t *testing.T) {
	cases := map[string]struct {
		multiMachineLabs bool
		maxMachines      int
		reason           string
	}{
		"switch off":            {false, 2, "multi_machine_labs_off"},
		"plan allows 1 machine": {true, 1, "too_many_machines"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLabRunFixture(t, c.multiMachineLabs, c.maxMachines)

			card := f.labCard(t)

			assert.Equal(t, false, card["launchable"])
			assert.Equal(t, c.reason, card["block_reason"])
		})
	}
}

func TestLabRunCard_WeighsTheWholeRunsBudget(t *testing.T) {
	f := newLabRunFixture(t, true, 2)
	assert.Equal(t, true, f.labCard(t)["launchable"])

	require.NoError(t, f.db.Model(&paymentModels.SubscriptionPlan{}).Where("name = ?", "Lab plan "+f.learner).
		Updates(map[string]any{"max_cpu": 1000, "max_memory_mb": 600}).Error)

	card := f.labCard(t)
	assert.Equal(t, false, card["launchable"], "one machine fits, two do not")
	assert.Equal(t, "budget_exhausted", card["block_reason"])
}

// The launcher shows how many machines a lab has, its main one included, on
// the card and in the scenario list.
func TestLabMachineCount_OnTheCardAndTheScenarioOutput(t *testing.T) {
	f := newLabRunFixture(t, true, 2)

	assert.EqualValues(t, 2, f.labCard(t)["machine_count"])

	var lab models.Scenario
	require.NoError(t, services.LabTopologyPreload(f.db).First(&lab, "id = ?", f.lab.ID).Error)
	output, err := scenarioRegistration.ScenarioToOutput(&lab)
	require.NoError(t, err)
	assert.Equal(t, 2, output.MachineCount)
}

// The organization's scenario list counts every machine of a lab, not its
// main one alone.
func TestLabMachineCount_InTheOrganizationsScenarioList(t *testing.T) {
	f := newLabRunFixture(t, true, 2)
	orgID := uuid.New()
	require.NoError(t, f.db.Model(&models.Scenario{}).Where("id = ?", f.lab.ID).Update("organization_id", orgID).Error)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("userId", "admin")
		c.Set("userRoles", []string{"administrator"})
		c.Next()
	})
	router.GET("/api/v1/organizations/:id/scenarios", scenarioController.NewScenarioManagementController(f.db).OrgListScenarios)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/organizations/"+orgID.String()+"/scenarios", nil))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.EqualValues(t, 2, list[0]["machine_count"])
}

// A lab's own template declares no image list of its own: the template list
// answers an empty list there, never null, next to its image.
func TestMachineTemplateOutput_LabOwnedTemplate_ImagesNeverNull(t *testing.T) {
	template := models.MachineTemplate{LabOwned: true, InstanceType: "debian/12", OsType: "deb"}

	wire, err := json.Marshal(scenarioRegistration.MachineTemplateToOutput(&template))

	require.NoError(t, err)
	assert.Contains(t, string(wire), `"compatible_instance_types":[]`)
	assert.Contains(t, string(wire), `"instance_type":"debian/12"`)
}
