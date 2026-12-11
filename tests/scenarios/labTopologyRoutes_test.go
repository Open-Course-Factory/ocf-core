package scenarios_test

// The generic lab topology routes (/scenario-machines, /scenario-switches,
// /scenario-cables) as a Member uses them, with the real registration and the
// real hooks: who writes a lab's network, under which switch and plan, and
// what shape the network may take.

import (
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

	"soli/formations/src/auth/casdoor"
	authMocks "soli/formations/src/auth/mocks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityErrors "soli/formations/src/entityManagement/errors"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

func labTopologyRouter(t *testing.T, db *gorm.DB, userID string, roles []string) *gin.Engine {
	t.Helper()
	originalSvc := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	scenarioRegistration.RegisterScenarioMachine(ems.GlobalEntityRegistrationService)
	scenarioRegistration.RegisterScenarioSwitch(ems.GlobalEntityRegistrationService)
	scenarioRegistration.RegisterScenarioCable(ems.GlobalEntityRegistrationService)
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = originalSvc })
	for _, hook := range scenarioHooks.NewLabTopologyHooks(db) {
		_ = hooks.GlobalHookRegistry.UnregisterHook(hook.GetName())
		require.NoError(t, hooks.GlobalHookRegistry.RegisterHook(hook))
		name := hook.GetName()
		t.Cleanup(func() { _ = hooks.GlobalHookRegistry.UnregisterHook(name) })
	}
	mockEnforcer := authMocks.NewMockEnforcer()
	mockEnforcer.EnforceFunc = func(params ...any) (bool, error) { return true, nil }
	originalEnforcer := casdoor.Enforcer
	casdoor.Enforcer = mockEnforcer
	t.Cleanup(func() { casdoor.Enforcer = originalEnforcer })

	gen := entityManagementController.NewGenericController(db, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Set("userId", userID)
		c.Set("userRoles", roles)
		c.Next()
	})
	for _, entity := range []string{"ScenarioMachine", "ScenarioSwitch", "ScenarioCable"} {
		base := ems.ResourceBasePath(entity)
		api.GET(base, gen.GetEntities)
		api.GET(base+"/:id", gen.GetEntity)
		api.POST(base, gen.AddEntity)
		api.PATCH(base+"/:id", gen.EditEntity)
		api.DELETE(base+"/:id", func(c *gin.Context) { gen.DeleteEntity(c, true) })
	}
	return r
}

// labTopologyFixture is a lab whose author may author machine templates, the
// machine_templates switch on and multi_machine_labs as given.
type labTopologyFixture struct {
	db       *gorm.DB
	author   string
	lab      *models.Scenario
	template models.MachineTemplate // a template of the lab's organization, two ports
}

func newLabTopologyFixture(t *testing.T, multiMachineLabs bool) labTopologyFixture {
	t.Helper()
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	switchMultiMachineLabs(t, db, multiMachineLabs)
	author, orgID := seedLabAuthor(t, db)
	template := makeTemplate(t, db, "router", &orgID, false)
	template.Ports = []models.MachinePort{{Name: "wan"}, {Name: "lan"}}
	require.NoError(t, db.Save(&template).Error)
	return labTopologyFixture{db: db, author: author, lab: makeScenario(t, db, "network-lab", author, &orgID, false), template: template}
}

func (f labTopologyFixture) as(t *testing.T, userID string, roles ...string) *gin.Engine {
	if len(roles) == 0 {
		roles = []string{"member"}
	}
	return labTopologyRouter(t, f.db, userID, roles)
}

func (f labTopologyFixture) addMachine(t *testing.T, r *gin.Engine, name string, order int) (int, map[string]any) {
	t.Helper()
	w := callTemplates(t, r, http.MethodPost, ems.ResourceBasePath("ScenarioMachine"), map[string]any{
		"scenario_id": f.lab.ID, "name": name, "machine_template_id": f.template.ID, "order": order,
	})
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func (f labTopologyFixture) countMachines(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, f.db.Model(&models.ScenarioMachine{}).Where("scenario_id = ?", f.lab.ID).Count(&n).Error)
	return n
}

func TestLabMachines_SwitchOff_NoSecondMachine(t *testing.T) {
	f := newLabTopologyFixture(t, false)

	code, _ := f.addMachine(t, f.as(t, f.author), "client", 1)

	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, int64(1), f.countMachines(t), "the lab keeps its main machine alone")
}

// No plan caps a lab's machines: its budget is weighed at launch.
func TestLabMachines_SwitchOn_NoPlanCapsTheMachines(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	r := f.as(t, f.author)

	code, body := f.addMachine(t, r, "client", 1)
	require.Equal(t, http.StatusCreated, code, body)
	assert.Equal(t, "client", body["name"])
	assert.Equal(t, f.template.ID.String(), body["machine_template_id"])

	code, body = f.addMachine(t, r, "server", 2)
	assert.Equal(t, http.StatusCreated, code, body)
	assert.Equal(t, int64(3), f.countMachines(t))
}

func TestLabMachines_Administrator_BoundByTheSwitchNotByThePlan(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	r := f.as(t, "admin-1", "administrator")

	for i, name := range []string{"one", "two", "three"} {
		code, body := f.addMachine(t, r, name, i+1)
		require.Equal(t, http.StatusCreated, code, body)
	}
	assert.Equal(t, int64(4), f.countMachines(t))
}

func TestLabMachines_SomeoneWhoDoesNotManageTheLab_Refused(t *testing.T) {
	f := newLabTopologyFixture(t, true)

	code, _ := f.addMachine(t, f.as(t, "learner-1"), "client", 1)

	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, int64(1), f.countMachines(t))
}

func TestLabMachines_ShapeChecked(t *testing.T) {
	base := ems.ResourceBasePath("ScenarioMachine")
	cases := map[string]func(t *testing.T, f labTopologyFixture, r *gin.Engine) (int, int){
		"a machine name is a hostname": func(t *testing.T, f labTopologyFixture, r *gin.Engine) (int, int) {
			code, _ := f.addMachine(t, r, "Not_A_Hostname", 1)
			return code, http.StatusBadRequest
		},
		"names are unique in a lab": func(t *testing.T, f labTopologyFixture, r *gin.Engine) (int, int) {
			code, _ := f.addMachine(t, r, f.lab.MainMachine().Name, 1)
			return code, http.StatusConflict
		},
		"a lab has one main machine": func(t *testing.T, f labTopologyFixture, r *gin.Engine) (int, int) {
			code, _ := f.addMachine(t, r, "client", models.MainMachineOrder)
			return code, http.StatusConflict
		},
		"the main machine goes only with its lab": func(t *testing.T, f labTopologyFixture, r *gin.Engine) (int, int) {
			return callTemplates(t, r, http.MethodDelete, base+"/"+f.lab.MainMachine().ID.String(), nil).Code, http.StatusConflict
		},
		"the main machine stays first": func(t *testing.T, f labTopologyFixture, r *gin.Engine) (int, int) {
			return callTemplates(t, r, http.MethodPatch, base+"/"+f.lab.MainMachine().ID.String(), map[string]any{"order": 3}).Code, http.StatusBadRequest
		},
	}
	for name, attempt := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLabTopologyFixture(t, true)
			code, want := attempt(t, f, f.as(t, f.author))
			assert.Equal(t, want, code)
			assert.Equal(t, int64(1), f.countMachines(t), "the lab keeps its main machine alone")
		})
	}
}

func TestLabMachines_MainMachine_RenamedAndPlaced(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	main := f.lab.MainMachine()

	w := callTemplates(t, f.as(t, f.author), http.MethodPatch, ems.ResourceBasePath("ScenarioMachine")+"/"+main.ID.String(),
		map[string]any{"name": "gateway", "x": 120.5})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var renamed models.ScenarioMachine
	require.NoError(t, f.db.First(&renamed, "id = ?", main.ID).Error)
	assert.Equal(t, "gateway", renamed.Name)
	assert.Equal(t, 120.5, renamed.X)
}

func TestLabMachines_TemplateOfAnotherOrganization_Refused(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	otherOrg := createTestOrg(t, f.db, "someone-else")
	foreign := makeTemplate(t, f.db, "foreign", &otherOrg, false)

	w := callTemplates(t, f.as(t, f.author), http.MethodPost, ems.ResourceBasePath("ScenarioMachine"), map[string]any{
		"scenario_id": f.lab.ID, "name": "client", "machine_template_id": foreign.ID, "order": 1,
	})

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

func (f labTopologyFixture) addSwitch(t *testing.T, r *gin.Engine, name, kind string) (int, map[string]any) {
	t.Helper()
	w := callTemplates(t, r, http.MethodPost, ems.ResourceBasePath("ScenarioSwitch"), map[string]any{
		"scenario_id": f.lab.ID, "name": name, "kind": kind,
	})
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func TestLabSwitches_SwitchOff_RefusedToAdministratorsToo(t *testing.T) {
	f := newLabTopologyFixture(t, false)

	code, _ := f.addSwitch(t, f.as(t, "admin-1", "administrator"), "lan", models.SwitchKindLab)

	assert.Equal(t, http.StatusForbidden, code)
}

func TestLabSwitches_KindDefaultsToLab(t *testing.T) {
	f := newLabTopologyFixture(t, true)

	code, body := f.addSwitch(t, f.as(t, f.author), "lan", "")

	require.Equal(t, http.StatusCreated, code, body)
	assert.Equal(t, models.SwitchKindLab, body["kind"])
}

func TestLabSwitches_ShapeChecked(t *testing.T) {
	cases := map[string]struct {
		existing, name, kind string
		want                 int
	}{
		"names are unique in a lab": {"lan", "lan", models.SwitchKindLab, http.StatusConflict},
		"a kind is lab or internet": {"", "dmz", "router", http.StatusBadRequest},
		"a switch name is a name":   {"", "1lan", models.SwitchKindLab, http.StatusBadRequest},
		"one internet switch a lab": {"wan", "wan2", models.SwitchKindInternet, http.StatusConflict},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLabTopologyFixture(t, true)
			r := f.as(t, f.author)
			if c.existing != "" {
				code, body := f.addSwitch(t, r, c.existing, c.kind)
				require.Equal(t, http.StatusCreated, code, body)
			}
			code, _ := f.addSwitch(t, r, c.name, c.kind)
			assert.Equal(t, c.want, code)
		})
	}
}

// cableFixture is a lab with a router (ports wan and lan) and two switches.
type cableFixture struct {
	labTopologyFixture
	r              *gin.Engine
	routerID       uuid.UUID
	lanID, otherID uuid.UUID
}

func newCableFixture(t *testing.T) cableFixture {
	f := newLabTopologyFixture(t, true)
	r := f.as(t, f.author)
	code, router := f.addMachine(t, r, "router", 1)
	require.Equal(t, http.StatusCreated, code, router)
	code, lan := f.addSwitch(t, r, "lan", models.SwitchKindLab)
	require.Equal(t, http.StatusCreated, code, lan)
	code, other := f.addSwitch(t, r, "dmz", models.SwitchKindLab)
	require.Equal(t, http.StatusCreated, code, other)
	return cableFixture{labTopologyFixture: f, r: r, routerID: uuid.MustParse(router["id"].(string)),
		lanID: uuid.MustParse(lan["id"].(string)), otherID: uuid.MustParse(other["id"].(string))}
}

func (f cableFixture) plug(t *testing.T, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body["scenario_id"] = f.lab.ID
	return callTemplates(t, f.r, http.MethodPost, ems.ResourceBasePath("ScenarioCable"), body)
}

func TestLabCables_ShapeChecked(t *testing.T) {
	cases := map[string]struct {
		body func(t *testing.T, f cableFixture) map[string]any
		want int
	}{
		"a port the template lacks": {func(t *testing.T, f cableFixture) map[string]any {
			return map[string]any{"machine_id": f.routerID, "port": "eth0", "switch_id": f.lanID}
		}, http.StatusBadRequest},
		"access and trunk at once": {func(t *testing.T, f cableFixture) map[string]any {
			return map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.lanID, "vlan": 10, "tagged_vlans": []int{20}}
		}, http.StatusBadRequest},
		"a VLAN out of range": {func(t *testing.T, f cableFixture) map[string]any {
			return map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.lanID, "tagged_vlans": []int{10, 4095}}
		}, http.StatusBadRequest},
		"a switch of another lab": {func(t *testing.T, f cableFixture) map[string]any {
			return map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.otherLabSwitch(t)}
		}, http.StatusBadRequest},
		"the same port again": {func(t *testing.T, f cableFixture) map[string]any {
			require.Equal(t, http.StatusCreated, f.plug(t, map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.lanID}).Code)
			return map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.otherID}
		}, http.StatusConflict},
		"a trunk": {func(t *testing.T, f cableFixture) map[string]any {
			return map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.lanID, "tagged_vlans": []int{10, 20}}
		}, http.StatusCreated},
		"an access port": {func(t *testing.T, f cableFixture) map[string]any {
			return map[string]any{"machine_id": f.routerID, "port": "wan", "switch_id": f.otherID, "vlan": 30}
		}, http.StatusCreated},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newCableFixture(t)
			w := f.plug(t, c.body(t, f))
			assert.Equal(t, c.want, w.Code, w.Body.String())
		})
	}
}

func TestLabCables_Trunk_StoresItsTaggedVlans(t *testing.T) {
	f := newCableFixture(t)
	require.Equal(t, http.StatusCreated, f.plug(t, map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.lanID, "tagged_vlans": []int{10, 20}}).Code)

	var trunk models.ScenarioCable
	require.NoError(t, f.db.First(&trunk, "port = ?", "lan").Error)
	assert.Equal(t, []int{10, 20}, trunk.TaggedVlans)
}

// otherLabSwitch is a real switch of another lab of the same author.
func (f cableFixture) otherLabSwitch(t *testing.T) uuid.UUID {
	t.Helper()
	other := makeScenario(t, f.db, "other-lab", f.author, f.lab.OrganizationID, false)
	sw := models.ScenarioSwitch{ScenarioID: other.ID, Name: "lan", Kind: models.SwitchKindLab}
	require.NoError(t, f.db.Create(&sw).Error)
	return sw.ID
}

// A PATCH may not move a cable onto another lab's switch either.
func TestLabCables_PatchOntoAnotherLabsSwitch_Refused(t *testing.T) {
	f := newCableFixture(t)
	w := f.plug(t, map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.lanID})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	w = callTemplates(t, f.r, http.MethodPatch, ems.ResourceBasePath("ScenarioCable")+"/"+created["id"].(string), map[string]any{"switch_id": f.otherLabSwitch(t)})

	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// A PATCH moves a cable's end to another machine of the lab, under a new
// cable's rules: a machine of this lab, a port it has, with no cable yet.
func TestLabCables_PatchOntoAnotherMachine(t *testing.T) {
	f := newCableFixture(t)
	code, client := f.addMachine(t, f.r, "client", 2)
	require.Equal(t, http.StatusCreated, code, client)
	plug := func(machineID any, port string) map[string]any {
		w := f.plug(t, map[string]any{"machine_id": machineID, "port": port, "switch_id": f.lanID})
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var cable map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cable))
		return cable
	}
	moved := plug(f.routerID, "lan")
	plug(client["id"], "lan")
	other := makeScenario(t, f.db, "other-lab", f.author, f.lab.OrganizationID, false)
	move := func(body map[string]any) int {
		return callTemplates(t, f.r, http.MethodPatch, ems.ResourceBasePath("ScenarioCable")+"/"+moved["id"].(string), body).Code
	}
	stored := func() (cable models.ScenarioCable) {
		require.NoError(t, f.db.First(&cable, "id = ?", moved["id"]).Error)
		return cable
	}

	assert.Equal(t, http.StatusConflict, move(map[string]any{"machine_id": client["id"]}), "its port lan has a cable")
	assert.Equal(t, http.StatusBadRequest, move(map[string]any{"machine_id": client["id"], "port": "nope"}))
	assert.Equal(t, http.StatusBadRequest, move(map[string]any{"machine_id": other.MainMachine().ID, "port": "eth0"}), "another lab's machine")
	assert.Equal(t, f.routerID, stored().MachineID)

	assert.Equal(t, http.StatusNoContent, move(map[string]any{"machine_id": client["id"], "port": "wan"}))
	assert.Equal(t, client["id"], stored().MachineID.String())
	assert.Equal(t, "wan", stored().Port)
}

// Someone who does not manage the lab can neither rename nor remove its machines.
func TestLabMachines_PatchAndDeleteByANonManager_Refused(t *testing.T) {
	f := newCableFixture(t)
	url := ems.ResourceBasePath("ScenarioMachine") + "/" + f.routerID.String()
	stranger := f.as(t, "stranger-"+uuid.NewString()[:6])

	assert.Equal(t, http.StatusForbidden, callTemplates(t, stranger, http.MethodPatch, url, map[string]any{"name": "pwned"}).Code)
	assert.Equal(t, http.StatusForbidden, callTemplates(t, stranger, http.MethodDelete, url, nil).Code)
	var router models.ScenarioMachine
	require.NoError(t, f.db.First(&router, "id = ?", f.routerID).Error)
	assert.Equal(t, "router", router.Name)
}

func TestLabCables_PatchedEndToEnd(t *testing.T) {
	f := newCableFixture(t)
	w := f.plug(t, map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.lanID, "vlan": 10})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	url := ems.ResourceBasePath("ScenarioCable") + "/" + created["id"].(string)

	w = callTemplates(t, f.r, http.MethodPatch, url, map[string]any{"vlan": 0, "tagged_vlans": []int{10, 11}, "switch_id": f.otherID})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var cable models.ScenarioCable
	require.NoError(t, f.db.First(&cable, "id = ?", created["id"]).Error)
	assert.Equal(t, 0, cable.Vlan)
	assert.Equal(t, []int{10, 11}, cable.TaggedVlans)
	assert.Equal(t, f.otherID, cable.SwitchID)

	w = callTemplates(t, f.r, http.MethodPatch, url, map[string]any{"vlan": 12})
	assert.Equal(t, http.StatusBadRequest, w.Code, "the trunk stays a trunk unless its tagged VLANs go: %s", w.Body.String())
}

func TestLabCables_GoWithTheirMachineOrSwitch(t *testing.T) {
	f := newCableFixture(t)
	require.Equal(t, http.StatusCreated, f.plug(t, map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.lanID}).Code)
	require.Equal(t, http.StatusCreated, f.plug(t, map[string]any{"machine_id": f.routerID, "port": "wan", "switch_id": f.otherID}).Code)

	require.Equal(t, http.StatusNoContent, callTemplates(t, f.r, http.MethodDelete, ems.ResourceBasePath("ScenarioSwitch")+"/"+f.lanID.String(), nil).Code)
	var cables int64
	require.NoError(t, f.db.Model(&models.ScenarioCable{}).Count(&cables).Error)
	assert.Equal(t, int64(1), cables, "the switch's cable goes with it")

	require.Equal(t, http.StatusNoContent, callTemplates(t, f.r, http.MethodDelete, ems.ResourceBasePath("ScenarioMachine")+"/"+f.routerID.String(), nil).Code)
	require.NoError(t, f.db.Model(&models.ScenarioCable{}).Count(&cables).Error)
	assert.Zero(t, cables, "the machine's cables go with it")
}

func TestLabTopology_ListedOnlyToThoseWhoSeeTheLab(t *testing.T) {
	f := newCableFixture(t)

	for who, want := range map[string]int{f.author: 2, "stranger-1": 0} {
		w := callTemplates(t, f.as(t, who), http.MethodGet, ems.ResourceBasePath("ScenarioMachine"), nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var page struct {
			Data []map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		assert.Len(t, page.Data, want, who)
	}
	w := callTemplates(t, f.as(t, "stranger-1"), http.MethodGet, ems.ResourceBasePath("ScenarioMachine")+"/"+f.routerID.String(), nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// Steps name the machine they run on: a rename carries them along, and a
// machine steps still run on is not removed.
func TestLabMachines_StepsFollowTheirMachine(t *testing.T) {
	f := newCableFixture(t)
	step := models.ScenarioStep{ScenarioID: f.lab.ID, Title: "Configure the router", Machine: "router"}
	require.NoError(t, f.db.Create(&step).Error)
	url := ems.ResourceBasePath("ScenarioMachine") + "/" + f.routerID.String()

	w := callTemplates(t, f.r, http.MethodPatch, url, map[string]any{"name": "gateway"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	require.NoError(t, f.db.First(&step, "id = ?", step.ID).Error)
	assert.Equal(t, "gateway", step.Machine)

	assert.Equal(t, http.StatusConflict, callTemplates(t, f.r, http.MethodDelete, url, nil).Code)
	assert.Equal(t, int64(2), f.countMachines(t))
}

// A machine moves to another template under the lab PATCH's rule
// (RequireTemplateTheLabMayRunOn): live, of the lab's organization or public.
func TestLabMachines_TemplateChange_SameRuleAsTheLab(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	r := f.as(t, f.author)
	code, body := f.addMachine(t, r, "client", 1)
	require.Equal(t, http.StatusCreated, code, body)
	url := ems.ResourceBasePath("ScenarioMachine") + "/" + body["id"].(string)

	now := time.Now()
	frozen := makeTemplate(t, f.db, "router-frozen", f.lab.OrganizationID, false)
	require.NoError(t, f.db.Model(&frozen).Update("frozen_at", &now).Error)
	assert.Equal(t, http.StatusBadRequest, callTemplates(t, r, http.MethodPatch, url, map[string]any{"machine_template_id": frozen.ID}).Code,
		"a frozen template keeps the labs that ran on it")

	public := makeTemplate(t, f.db, "public-debian", nil, true)
	require.Equal(t, http.StatusNoContent, callTemplates(t, r, http.MethodPatch, url, map[string]any{"machine_template_id": public.ID}).Code)
}

// A cabled machine moves on the drawing: its cables stay on its template's ports.
func TestLabMachines_CabledMachineMoved_Saved(t *testing.T) {
	f := newCableFixture(t)
	require.Equal(t, http.StatusCreated, f.plug(t, map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": f.lanID}).Code)

	w := callTemplates(t, f.r, http.MethodPatch, ems.ResourceBasePath("ScenarioMachine")+"/"+f.routerID.String(), map[string]any{"x": 42})

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var machine models.ScenarioMachine
	require.NoError(t, f.db.First(&machine, "id = ?", f.routerID).Error)
	assert.Equal(t, 42.0, machine.X)
}

// cableTheMainMachine plugs the main machine's eth0 into a new switch.
func (f labTopologyFixture) cableTheMainMachine(t *testing.T) {
	t.Helper()
	r := f.as(t, f.author)
	code, sw := f.addSwitch(t, r, "lan", models.SwitchKindLab)
	require.Equal(t, http.StatusCreated, code, sw)
	w := callTemplates(t, r, http.MethodPost, ems.ResourceBasePath("ScenarioCable"), map[string]any{
		"scenario_id": f.lab.ID, "machine_id": f.lab.MainMachine().ID, "port": "eth0", "switch_id": sw["id"],
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

// The lab PATCH moves the main machine to another template under the machine
// PATCH's rule: the new template has the ports its cables plug into.
func TestLabTopology_LabPatchRepoint_TemplateWithoutACabledPort_Conflict(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	f.cableTheMainMachine(t)
	before := labTemplateID(t, f.db, f.lab.ID)

	err := scenarioHooks.NewScenarioMachineTemplateHook(f.db).Execute(&hooks.HookContext{
		EntityName: "Scenario", HookType: hooks.BeforeUpdate, OldEntity: f.lab,
		NewEntity: map[string]any{"machine_template_id": f.template.ID}, // ports wan, lan: no eth0
		UserID:    f.author, UserRoles: []string{"member"},
	})

	var entityErr *entityErrors.EntityError
	require.ErrorAs(t, err, &entityErr)
	assert.Equal(t, http.StatusConflict, entityErr.HTTPStatus, entityErr.Message)
	assert.Equal(t, before, labTemplateID(t, f.db, f.lab.ID), "the main machine stays on its template")
}

// A template edit that drops a port a lab's cable plugs into is refused: the
// lab would no longer run.
func TestMachineTemplateEdit_DroppingACabledPort_Conflict(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	f.cableTheMainMachine(t)
	templateID := labTemplateID(t, f.db, f.lab.ID)
	r := machineTemplateRouter(t, f.db, "admin-1", []string{"administrator"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+templateID.String(),
		map[string]any{"ports": []map[string]any{{"name": "ens3"}}, "mode": "all"})

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, []string{models.DefaultPortName}, reloadTemplate(t, f.db, templateID).PortNames())
}

// The internet switch follows tt-backend's lab runs (backend/lab_runs.go
// validateLabInternetPort and validateLabNIC): no VLAN, one port per machine,
// and that port is eth0 inside, so no other cabled port is named eth0.
func TestLabCables_InternetSwitch_TtBackendRules(t *testing.T) {
	f := newCableFixture(t)
	code, wan := f.addSwitch(t, f.r, "wan", models.SwitchKindInternet)
	require.Equal(t, http.StatusCreated, code, wan)
	internetID := uuid.MustParse(wan["id"].(string))

	w := f.plug(t, map[string]any{"machine_id": f.routerID, "port": "wan", "switch_id": internetID, "vlan": 10})
	assert.Equal(t, http.StatusBadRequest, w.Code, "the internet switch carries no VLAN: %s", w.Body.String())
	require.Equal(t, http.StatusCreated, f.plug(t, map[string]any{"machine_id": f.routerID, "port": "wan", "switch_id": internetID}).Code)
	w = f.plug(t, map[string]any{"machine_id": f.routerID, "port": "lan", "switch_id": internetID})
	assert.Equal(t, http.StatusConflict, w.Code, "one port per machine on the internet switch: %s", w.Body.String())

	main := f.lab.MainMachine() // one port, eth0
	gateway := makeTemplate(t, f.db, "gateway", f.lab.OrganizationID, false)
	gateway.Ports = []models.MachinePort{{Name: "eth0"}, {Name: "uplink"}}
	require.NoError(t, f.db.Save(&gateway).Error)
	code, body := f.addMachineOn(t, "gw", 2, gateway.ID)
	require.Equal(t, http.StatusCreated, code, body)
	gw := uuid.MustParse(body["id"].(string))
	require.Equal(t, http.StatusCreated, f.plug(t, map[string]any{"machine_id": gw, "port": "uplink", "switch_id": internetID}).Code)
	w = f.plug(t, map[string]any{"machine_id": gw, "port": "eth0", "switch_id": f.lanID})
	assert.Equal(t, http.StatusConflict, w.Code, "uplink is eth0 inside: %s", w.Body.String())
	require.Equal(t, http.StatusCreated, f.plug(t, map[string]any{"machine_id": main.ID, "port": "eth0", "switch_id": internetID}).Code,
		"eth0 on the internet switch is fine")
}

func (f cableFixture) addMachineOn(t *testing.T, name string, order int, templateID uuid.UUID) (int, map[string]any) {
	t.Helper()
	w := callTemplates(t, f.r, http.MethodPost, ems.ResourceBasePath("ScenarioMachine"), map[string]any{
		"scenario_id": f.lab.ID, "name": name, "machine_template_id": templateID, "order": order,
	})
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

// A list filtered on one lab answers its parts to whoever sees that lab, and
// nothing to anyone else.
func TestLabTopology_ListFilteredOnALab_OnlyToThoseWhoSeeIt(t *testing.T) {
	f := newCableFixture(t)
	other := makeScenario(t, f.db, "other-lab", f.author, f.lab.OrganizationID, false)

	for who, want := range map[string]int{f.author: 2, "stranger-1": 0} {
		w := callTemplates(t, f.as(t, who), http.MethodGet, ems.ResourceBasePath("ScenarioMachine")+"?scenario_id="+f.lab.ID.String(), nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var page struct {
			Data []map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		assert.Len(t, page.Data, want, who)
		for _, machine := range page.Data {
			assert.Equal(t, f.lab.ID.String(), machine["scenario_id"], "never another lab's: %s", other.ID)
		}
	}
}

// A colleague's lab machine is theirs: no machine of this lab runs on its
// own template, or this lab's teacher would edit it from here.
func TestLabMachines_AnotherLabsOwnTemplate_Refused(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	colleaguesLab := makeScenario(t, f.db, "colleagues-lab", "colleague", f.lab.OrganizationID, false)

	w := callTemplates(t, f.as(t, f.author), http.MethodPost, ems.ResourceBasePath("ScenarioMachine"), map[string]any{
		"scenario_id": f.lab.ID, "name": "client", "machine_template_id": colleaguesLab.MainMachine().MachineTemplateID, "order": 1,
	})

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "another lab's own machine")
	assert.Equal(t, int64(1), f.countMachines(t))
}

// Any machine's own template follows its lab, not only the main one's: a
// colleague who teaches in the organization may not change it.
func TestLabMachines_ColleagueOnAnotherMachinesOwnTemplate_Forbidden(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	colleague := seedTemplateAuthorIn(t, f.db, *f.lab.OrganizationID, "teacher", true)
	router := models.ScenarioMachine{ScenarioID: f.lab.ID, Name: "router", Order: 1, MachineTemplateID: f.template.ID}
	require.NoError(t, f.db.Create(&router).Error)
	ownID, err := models.GiveMachineItsOwnTemplate(f.db, f.lab, router)
	require.NoError(t, err)
	r := machineTemplateRouter(t, f.db, colleague, []string{"member"})

	w := callTemplates(t, r, http.MethodPatch, "/machine-templates/"+ownID.String(), map[string]any{"setup_script": "echo theirs", "mode": "all"})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "another lab's own machine")

	w = callTemplates(t, r, http.MethodGet, "/machine-templates/"+ownID.String(), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out struct {
		CanManage bool `json:"can_manage"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.False(t, out.CanManage)

	author := machineTemplateRouter(t, f.db, f.author, []string{"member"})
	assert.Equal(t, http.StatusNoContent, callTemplates(t, author, http.MethodPatch, "/machine-templates/"+ownID.String(), map[string]any{"setup_script": "echo mine", "mode": "all"}).Code)
}

// A template only a secondary machine runs on is in use: the managers'
// unused list counts every machine of a lab, not only its main one.
func TestMachineTemplateList_Unused_ASecondaryMachinesTemplateIsUsed(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	router := models.ScenarioMachine{ScenarioID: f.lab.ID, Name: "router", Order: 1, MachineTemplateID: f.template.ID}
	require.NoError(t, f.db.Create(&router).Error)
	unpicked := makeTemplate(t, f.db, "unpicked", f.lab.OrganizationID, false)

	ids := listTemplateIDs(t, machineTemplateRouter(t, f.db, "admin-1", []string{"administrator"}), "/machine-templates?unused=true")
	assert.Equal(t, []uuid.UUID{unpicked.ID}, ids)
	assert.Equal(t, 1, readTemplateUse(t, machineTemplateRouter(t, f.db, "admin-1", []string{"administrator"}), f.template.ID).UsedByLabs)
}

// A machine removed from a lab stops crediting its template with the lab's
// runs: only runs started while it was there count.
func TestLastRunOn_RemovedMachine_LaterRunsDoNotCount(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	router := models.ScenarioMachine{ScenarioID: f.lab.ID, Name: "router", Order: 1, MachineTemplateID: f.template.ID}
	require.NoError(t, f.db.Create(&router).Error)
	whileThere := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	require.NoError(t, f.db.Create(&models.ScenarioSession{ScenarioID: f.lab.ID, UserID: "learner", Status: "completed", StartedAt: whileThere}).Error)
	require.NoError(t, f.db.Delete(&router).Error)
	require.NoError(t, f.db.Create(&models.ScenarioSession{ScenarioID: f.lab.ID, UserID: "learner", Status: "active", StartedAt: time.Now().Add(time.Minute)}).Error)

	lastRun, err := models.LastRunOn(f.db, f.template.ID)
	require.NoError(t, err)
	require.NotNil(t, lastRun)
	assert.WithinDuration(t, whileThere, *lastRun, time.Second)
}

// The template use queries on the production database.
func TestTemplateUse_Postgres(t *testing.T) {
	db := postgresSchema(t)
	require.NoError(t, db.AutoMigrate(&models.MachineTemplate{}, &models.ScenarioInstanceType{}, &models.Scenario{}, &models.ScenarioMachine{}, &models.ScenarioSession{}, &terminalModels.Terminal{}))
	used := models.MachineTemplate{Name: "used", InstanceType: "s"}
	unused := models.MachineTemplate{Name: "unused", InstanceType: "s"}
	require.NoError(t, db.Create(&used).Error)
	require.NoError(t, db.Create(&unused).Error)
	lab := models.Scenario{Name: "lab", Title: "Lab", Machines: []models.ScenarioMachine{{Name: "main", MachineTemplateID: used.ID}}}
	require.NoError(t, db.Create(&lab).Error)
	started := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, db.Create(&models.ScenarioSession{ScenarioID: lab.ID, UserID: "learner", Status: "completed", StartedAt: started}).Error)

	var unusedIDs []string
	require.NoError(t, db.Model(&models.MachineTemplate{}).Where("id NOT IN (?)", models.TemplatesInUse(db.Session(&gorm.Session{NewDB: true}))).
		Where("id IN ?", []string{used.ID.String(), unused.ID.String()}).Pluck("id", &unusedIDs).Error)
	assert.Equal(t, []string{unused.ID.String()}, unusedIDs)
	lastRun, err := models.LastRunOn(db, used.ID)
	require.NoError(t, err)
	require.NotNil(t, lastRun)
	assert.WithinDuration(t, started, *lastRun, time.Second)
	var mayRunOn []string
	require.NoError(t, models.TemplatesALabMayRunOn(db, &lab).Pluck("machine_templates.id", &mayRunOn).Error)
	assert.ElementsMatch(t, []string{used.ID.String(), unused.ID.String()}, mayRunOn)
}

// The editor's list for a lab holds the own template of each of its machines.
func TestMachineTemplateList_ForLab_EveryMachinesOwnTemplate(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	router := models.ScenarioMachine{ScenarioID: f.lab.ID, Name: "router", Order: 1, MachineTemplateID: f.template.ID}
	require.NoError(t, f.db.Create(&router).Error)
	routersOwn, err := models.GiveMachineItsOwnTemplate(f.db, f.lab, router)
	require.NoError(t, err)

	ids := listTemplateIDs(t, machineTemplateRouter(t, f.db, f.author, []string{"member"}), "/machine-templates?for_lab="+f.lab.ID.String())
	assert.Contains(t, ids, routersOwn)
	assert.Contains(t, ids, f.lab.MainMachine().MachineTemplateID)
}

// A run machine records the template it started on: that template is the one
// credited, even once its lab has moved to another.
func TestLastRunOn_CreditsTheTemplateTheRunMachineStartedOn(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	before := makeTemplate(t, f.db, "before", f.lab.OrganizationID, false)
	started := time.Now().Add(-time.Hour).Truncate(time.Second)
	terminal := terminalModels.Terminal{SessionID: "run-on-before", UserID: "learner", State: terminalModels.StateDeleted,
		ExpiresAt: started.Add(time.Hour), UserTerminalKeyID: uuid.New(), MachineTemplateID: &before.ID}
	terminal.CreatedAt = started
	require.NoError(t, f.db.Create(&terminal).Error)
	require.NoError(t, f.db.Create(&models.ScenarioSession{ScenarioID: f.lab.ID, UserID: "learner", Status: "completed",
		StartedAt: started, TerminalSessionID: &terminal.SessionID}).Error)

	onBefore, err := models.LastRunOn(f.db, before.ID)
	require.NoError(t, err)
	require.NotNil(t, onBefore, "the template the machine started on")
	assert.WithinDuration(t, started, *onBefore, time.Second)
	onCurrent, err := models.LastRunOn(f.db, f.template.ID)
	require.NoError(t, err)
	assert.Nil(t, onCurrent, "the lab's current template never ran this run")
}
