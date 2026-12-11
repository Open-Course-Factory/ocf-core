package scenarios_test

// A lab's network travels in its JSON file: the topology block lists its
// machines, switches and cables by name, and the steps name their machine.
// Export then import gives the same network; a file without the block is a
// single-machine lab, as before.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	configModels "soli/formations/src/configuration/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/hooks"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

var administrator = []string{"administrator"}

// networkLabInput is a router lab: the main machine, a router on a public
// template, an inline client with two ports, a LAN switch with VLANs, the
// internet switch, and a step on the router.
func networkLabInput() dto.SeedScenarioInput {
	desktop := models.ScenarioMachineDisplayDesktop
	return dto.SeedScenarioInput{
		Title: "Router lab", InstanceType: "s", Hostname: "admin",
		Topology: &dto.SeedTopologyInput{
			Machines: []dto.SeedLabMachineInput{
				{Name: "admin", Order: 0, X: 10, Y: 20},
				{Name: "router", Order: 1, X: 100, Template: "public-router"},
				{Name: "client", Order: 2, X: 200, Y: 50, Machine: &dto.SeedMachineInput{
					InstanceType: "m", SetupScript: "echo client", RequiredFeatures: []string{"network"},
					CompatibleInstanceTypes: []string{"debian-13"}, MachineDisplay: &desktop, MachineApps: []string{"htop"},
					Ports: []models.MachinePort{{Name: "eth0"}, {Name: "eth1", Role: "lan"}},
				}},
			},
			Switches: []dto.SeedLabSwitchInput{
				{Name: "lan", Kind: models.SwitchKindLab, X: 150},
				{Name: "wan", Kind: models.SwitchKindInternet},
			},
			Cables: []dto.SeedLabCableInput{
				{Machine: "router", Port: "lan", Switch: "lan", TaggedVlans: []int{10, 20}},
				{Machine: "router", Port: "wan", Switch: "wan"},
				{Machine: "client", Port: "eth1", Switch: "lan", Vlan: 10},
				{Machine: "admin", Port: "eth0", Switch: "lan", Vlan: 20},
			},
		},
		Steps: []dto.SeedStepInput{
			{Title: "Look around"},
			{Title: "Configure the router", Machine: "router", VerifyScript: "ip a"},
		},
	}
}

// enableNetworkLabs turns both platform switches on and adds the public
// router template the lab references.
func enableNetworkLabs(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, key := range []string{terminalServices.MachineTemplatesFeatureKey, terminalServices.MultiMachineLabsFeatureKey} {
		require.NoError(t, db.Create(&configModels.Feature{Key: key, Name: key, Enabled: true}).Error)
	}
	require.NoError(t, db.Create(&models.MachineTemplate{Name: "public-router", Title: "Router", IsPublic: true, InstanceType: "s",
		Ports: []models.MachinePort{{Name: "wan", Role: "wan"}, {Name: "lan", Role: "lan"}}}).Error)
}

// labNetwork is a lab's network in the file's terms, for comparing two labs.
func labNetwork(t *testing.T, db *gorm.DB, labID uuid.UUID) *dto.SeedTopologyInput {
	t.Helper()
	exported, err := services.NewScenarioExportService(db).ExportAsJSON(labID)
	require.NoError(t, err)
	require.NotNil(t, exported.Topology, "a multi-machine lab exports its network")
	return exported.Topology
}

func runLabTopologyRoundTripContract(t *testing.T, db *gorm.DB) {
	enableNetworkLabs(t, db)
	seeder := services.NewScenarioSeedService(db)
	lab, _, err := seeder.SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)

	exported, err := services.NewScenarioExportService(db).ExportAsJSON(lab.ID)
	require.NoError(t, err)
	raw, err := json.Marshal(exported)
	require.NoError(t, err)
	var reimport dto.SeedScenarioInput
	require.NoError(t, json.Unmarshal(raw, &reimport))
	reimport.Title = "Router lab again"
	copied, _, err := seeder.SeedScenario(reimport, "admin-1", administrator, nil)
	require.NoError(t, err)

	want := networkLabInput().Topology
	got := labNetwork(t, db, copied.ID)
	require.Len(t, got.Machines, 3)
	assert.Equal(t, want.Machines[0], got.Machines[0], "the main machine: its name and place")
	assert.Equal(t, want.Machines[1], got.Machines[1], "a public template travels by name")
	assert.Equal(t, "client", got.Machines[2].Name)
	require.NotNil(t, got.Machines[2].Machine, "a lab's own machine travels inline")
	assert.Equal(t, "echo client", got.Machines[2].Machine.SetupScript)
	assert.Equal(t, []string{"network"}, got.Machines[2].Machine.RequiredFeatures)
	assert.Equal(t, []string{"debian-13"}, got.Machines[2].Machine.CompatibleInstanceTypes)
	assert.Equal(t, want.Machines[2].Machine.MachineDisplay, got.Machines[2].Machine.MachineDisplay, "what each machine shows travels")
	assert.Equal(t, []string{"htop"}, got.Machines[2].Machine.MachineApps)
	assert.Equal(t, want.Machines[2].Machine.Ports, got.Machines[2].Machine.Ports)
	assert.ElementsMatch(t, want.Switches, got.Switches)
	assert.ElementsMatch(t, want.Cables, got.Cables)

	exportedSteps, err := services.NewScenarioExportService(db).ExportAsJSON(copied.ID)
	require.NoError(t, err)
	assert.Equal(t, "", exportedSteps.Steps[0].Machine)
	assert.Equal(t, "router", exportedSteps.Steps[1].Machine)
}

func TestLabTopology_ExportThenImport_SameNetwork(t *testing.T) {
	runLabTopologyRoundTripContract(t, freshTestDB(t))
}

func TestLabTopology_ExportThenImport_SameNetwork_Postgres(t *testing.T) {
	db := postgresSchema(t)
	require.NoError(t, db.AutoMigrate(&models.ProjectFile{}, &models.MachineTemplate{}, &models.Scenario{},
		&models.ScenarioMachine{}, &models.ScenarioSwitch{}, &models.ScenarioCable{}, &models.ScenarioStep{},
		&models.ScenarioStepHint{}, &models.ScenarioStepQuestion{}, &models.ScenarioInstanceType{},
		&models.ScenarioTranslation{}, &models.ScenarioStepTranslation{}, &models.ScenarioLexiconEntry{},
		&models.ScenarioLexiconName{}, &configModels.Feature{}))
	runLabTopologyRoundTripContract(t, db)
}

func countLabRows(t *testing.T, db *gorm.DB, model any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(model).Count(&n).Error)
	return n
}

func TestLabTopology_Import_SwitchOff_RefusedAndNothingWritten(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	switchMultiMachineLabs(t, db, false)

	_, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), "admin-1", administrator, nil)

	require.ErrorIs(t, err, services.ErrLabTopologyRefused)
	assert.Contains(t, err.Error(), "not available on this platform")
	assert.Zero(t, countLabRows(t, db, &models.Scenario{}), "nothing of the file is written")
}

// No plan caps a lab's machines: its budget is weighed at launch.
func TestLabTopology_Import_MoreMachinesThanThePlanOnceAllowed_Accepted(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	author, orgID := seedLabAuthor(t, db)

	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), author, []string{"member"}, &orgID)

	require.NoError(t, err)
	assert.EqualValues(t, 3, countLabRows(t, db.Where("scenario_id = ?", lab.ID), &models.ScenarioMachine{}))
}

func TestLabTopology_OrgImportJSON_SwitchOff_Answers403(t *testing.T) {
	db := freshTestDB(t)
	switchMachineTemplates(t, db, true)
	author, orgID := seedLabAuthor(t, db)
	body, err := json.Marshal(networkLabInput())
	require.NoError(t, err)

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/organizations/"+orgID.String()+"/scenarios/import-json", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	setupImportHardeningRouter(db, author).ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "not available on this platform")
}

func TestLabTopology_Import_ProblemsInTheFile_Refused(t *testing.T) {
	cases := map[string]func(*dto.SeedScenarioInput){
		"a step on a machine the lab lacks": func(in *dto.SeedScenarioInput) { in.Steps[1].Machine = "printer" },
		"an unknown public template":        func(in *dto.SeedScenarioInput) { in.Topology.Machines[1].Template = "nowhere" },
		"a port the template lacks":         func(in *dto.SeedScenarioInput) { in.Topology.Cables[0].Port = "eth9" },
		"a cable to an unknown switch":      func(in *dto.SeedScenarioInput) { in.Topology.Cables[0].Switch = "dmz" },
		"two internet switches": func(in *dto.SeedScenarioInput) {
			in.Topology.Switches = append(in.Topology.Switches, dto.SeedLabSwitchInput{Name: "wan2", Kind: models.SwitchKindInternet})
		},
		"a machine with both a template and an inline machine": func(in *dto.SeedScenarioInput) {
			in.Topology.Machines[1].Machine = &dto.SeedMachineInput{InstanceType: "s"}
		},
		"a machine named twice": func(in *dto.SeedScenarioInput) { in.Topology.Machines[2].Name = "router" },
		"two main machines": func(in *dto.SeedScenarioInput) {
			in.Topology.Machines = append(in.Topology.Machines, dto.SeedLabMachineInput{Name: "boss", Order: models.MainMachineOrder})
		},
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			db := freshTestDB(t)
			enableNetworkLabs(t, db)
			input := networkLabInput()
			spoil(&input)

			_, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)

			var contentErr *services.ScenarioContentError
			require.ErrorAs(t, err, &contentErr)
			assert.Zero(t, countLabRows(t, db, &models.Scenario{}), "nothing of the file is written")
		})
	}
}

func TestLabTopology_Reimport_WithoutTheBlockKeeps_WithItReplaces(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	seeder := services.NewScenarioSeedService(db)
	lab, _, err := seeder.SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)

	plain := networkLabInput()
	plain.Topology = nil // step 2 still runs on the kept router
	_, isUpdate, err := seeder.SeedScenario(plain, "admin-1", administrator, nil)
	require.NoError(t, err)
	require.True(t, isUpdate)
	assert.Len(t, labNetwork(t, db, lab.ID).Machines, 3, "a file without the block keeps the lab's network")

	var client models.ScenarioMachine
	require.NoError(t, db.Preload("MachineTemplate").First(&client, "scenario_id = ? AND name = ?", lab.ID, "client").Error)
	assert.True(t, client.MachineTemplate.LabOwned, "an inline machine's template is the lab's own")

	smaller := networkLabInput()
	smaller.Topology.Machines = smaller.Topology.Machines[:2]
	smaller.Topology.Cables = smaller.Topology.Cables[:2]
	_, _, err = seeder.SeedScenario(smaller, "admin-1", administrator, nil)
	require.NoError(t, err)
	got := labNetwork(t, db, lab.ID)
	assert.Len(t, got.Machines, 2, "the block replaces the network")
	assert.Len(t, got.Cables, 2)
	assert.True(t, templateLive(t, db, client.MachineTemplateID), "the removed machine's own template stays, unused")
	var router models.ScenarioMachine
	require.NoError(t, db.First(&router, "scenario_id = ? AND name = ?", lab.ID, "router").Error)
	assert.True(t, templateLive(t, db, router.MachineTemplateID), "a public template stays")
}

// The archive (index.json, extensions.ocf) carries the same block: the
// challenges repository writes its labs in that format.
func TestLabTopology_ArchiveExportThenImport_SameNetwork(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)
	before := labNetwork(t, db, lab.ID)

	zipBytes, _, err := services.NewScenarioExportService(db).ExportAsArchive(lab.ID)
	require.NoError(t, err)
	org := uuid.New()
	imported, err := services.NewScenarioImporterService(db).ImportFromDirectory(extractArchiveForTest(t, zipBytes), "admin-1", administrator, &org, "upload")
	require.NoError(t, err)

	after := labNetwork(t, db, imported.ID)
	assert.Equal(t, before.Machines[:2], after.Machines[:2])
	assert.Equal(t, before.Machines[2].Machine.SetupScript, after.Machines[2].Machine.SetupScript)
	assert.ElementsMatch(t, before.Switches, after.Switches)
	assert.ElementsMatch(t, before.Cables, after.Cables)
	exported, err := services.NewScenarioExportService(db).ExportAsJSON(imported.ID)
	require.NoError(t, err)
	assert.Equal(t, "router", exported.Steps[1].Machine)
}

func TestLabTopology_ArchiveImport_SwitchOff_Refused(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)
	zipBytes, _, err := services.NewScenarioExportService(db).ExportAsArchive(lab.ID)
	require.NoError(t, err)
	require.NoError(t, db.Model(&configModels.Feature{}).Where("key = ?", terminalServices.MultiMachineLabsFeatureKey).Update("enabled", false).Error)

	org := uuid.New()
	_, err = services.NewScenarioImporterService(db).ImportFromDirectory(extractArchiveForTest(t, zipBytes), "admin-1", administrator, &org, "upload")

	require.ErrorIs(t, err, services.ErrLabTopologyRefused)
}

// An inline machine is a machine template of the lab's own: the file may not
// store one the template routes would refuse.
func TestLabTopology_Import_InlineMachineBreakingTemplateRules_Refused(t *testing.T) {
	cases := map[string]func(*dto.SeedMachineInput){
		"a port named twice":       func(m *dto.SeedMachineInput) { m.Ports = []models.MachinePort{{Name: "eth0"}, {Name: "eth0"}} },
		"a port that is no ifname": func(m *dto.SeedMachineInput) { m.Ports = []models.MachinePort{{Name: "eth0; reboot"}} },
		"a bad hostname":           func(m *dto.SeedMachineInput) { m.Hostname = "Not_A_Host!" },
		"an unknown display":       func(m *dto.SeedMachineInput) { d := "hologram"; m.MachineDisplay = &d },
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			db := freshTestDB(t)
			enableNetworkLabs(t, db)
			input := networkLabInput()
			input.Topology.Cables = input.Topology.Cables[:2] // no cable on the client's ports
			spoil(input.Topology.Machines[2].Machine)

			_, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)

			var contentErr *services.ScenarioContentError
			require.ErrorAs(t, err, &contentErr, "stored instead of refused")
			assert.Zero(t, countLabRows(t, db, &models.Scenario{}), "nothing of the file is written")
			assert.Zero(t, countLabRows(t, db, &models.ScenarioMachine{}))
		})
	}
}

// The inline machine's template is named after the lab and the machine,
// trimmed to what its columns hold.
func TestLabTopology_Import_InlineMachineOfALongLab_NameTrimmed(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	input := networkLabInput()
	input.Title = strings.Repeat("t", 500) // the lab's name is its title's slug

	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)
	require.NoError(t, err)

	var client models.ScenarioMachine
	require.NoError(t, db.Preload("MachineTemplate").First(&client, "scenario_id = ? AND name = ?", lab.ID, "client").Error)
	assert.LessOrEqual(t, utf8.RuneCountInString(client.MachineTemplate.Name), 255)
	assert.LessOrEqual(t, utf8.RuneCountInString(client.MachineTemplate.Title), 500)
	assert.True(t, strings.HasSuffix(client.MachineTemplate.Name, "-client"))
}

// The main machine's ports travel with the scenario's own machine fields: a
// lab cabled on one of them exports a file that imports the same network.
func TestLabTopology_MainMachinePorts_ExportThenImport(t *testing.T) {
	f := newLabTopologyFixture(t, true)
	require.NoError(t, scenarioHooks.NewScenarioMachineTemplateHook(f.db).Execute(&hooks.HookContext{
		EntityName: "Scenario", HookType: hooks.BeforeUpdate, OldEntity: f.lab,
		NewEntity: map[string]any{"machine_template_id": f.template.ID}, // ports wan, lan
		UserID:    f.author, UserRoles: []string{"member"},
	}))
	r := f.as(t, f.author)
	code, sw := f.addSwitch(t, r, "lan", models.SwitchKindLab)
	require.Equal(t, http.StatusCreated, code, sw)
	w := callTemplates(t, r, http.MethodPost, ems.ResourceBasePath("ScenarioCable"), map[string]any{
		"scenario_id": f.lab.ID, "machine_id": f.lab.MainMachine().ID, "port": "lan", "switch_id": sw["id"],
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	require.NoError(t, f.db.Create(&models.ScenarioStep{ScenarioID: f.lab.ID, Title: "Look"}).Error)

	exported, err := services.NewScenarioExportService(f.db).ExportAsJSON(f.lab.ID)
	require.NoError(t, err)
	assert.Equal(t, f.template.Ports, exported.Ports)
	raw, err := json.Marshal(exported)
	require.NoError(t, err)
	var reimport dto.SeedScenarioInput
	require.NoError(t, json.Unmarshal(raw, &reimport))
	reimport.Title = "Network lab again"
	copied, _, err := services.NewScenarioSeedService(f.db).SeedScenario(reimport, f.author, []string{"member"}, f.lab.OrganizationID)
	require.NoError(t, err)

	assert.Equal(t, []string{"wan", "lan"}, reloadTemplate(t, f.db, labTemplateID(t, f.db, copied.ID)).PortNames())
	assert.ElementsMatch(t, labNetwork(t, f.db, f.lab.ID).Cables, labNetwork(t, f.db, copied.ID).Cables)
}

// A re-import that names the main machine's ports writes them; one that does
// not keeps them.
func TestLabTopology_Reimport_MainMachinePorts_WrittenWhenNamed(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	seeder := services.NewScenarioSeedService(db)
	input := networkLabInput()
	input.Topology.Cables = input.Topology.Cables[:3] // nothing on the main machine
	lab, _, err := seeder.SeedScenario(input, "admin-1", administrator, nil)
	require.NoError(t, err)

	input.Ports = []models.MachinePort{{Name: "eth0"}, {Name: "mgmt0", Role: "mgmt"}}
	_, _, err = seeder.SeedScenario(input, "admin-1", administrator, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"eth0", "mgmt0"}, reloadTemplate(t, db, labTemplateID(t, db, lab.ID)).PortNames())

	input.Ports = nil
	_, _, err = seeder.SeedScenario(input, "admin-1", administrator, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"eth0", "mgmt0"}, reloadTemplate(t, db, labTemplateID(t, db, lab.ID)).PortNames(), "absent keeps")
}

// A re-import without the block keeps the network, so it may not drop a port
// a kept cable plugs into.
func TestLabTopology_ReimportWithoutTheBlock_DroppingACabledPort_Refused(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	seeder := services.NewScenarioSeedService(db)
	lab, _, err := seeder.SeedScenario(networkLabInput(), "admin-1", administrator, nil) // admin:eth0 is cabled
	require.NoError(t, err)

	plain := networkLabInput()
	plain.Topology = nil
	plain.Ports = []models.MachinePort{{Name: "ens3"}}
	_, _, err = seeder.SeedScenario(plain, "admin-1", administrator, nil)

	var contentErr *services.ScenarioContentError
	require.ErrorAs(t, err, &contentErr)
	assert.Equal(t, []string{models.DefaultPortName}, reloadTemplate(t, db, labTemplateID(t, db, lab.ID)).PortNames())
}

// A single-machine lab whose main machine was renamed or placed exports the
// block, so its steps find their machine again; one left as created exports
// none, as before topologies.
func TestLabTopology_SingleMachine_RenamedMain_ExportThenImport(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	seeder := services.NewScenarioSeedService(db)
	lab, _, err := seeder.SeedScenario(dto.SeedScenarioInput{Title: "Solo lab", InstanceType: "s", Hostname: "admin",
		Steps: []dto.SeedStepInput{{Title: "One"}}}, "admin-1", administrator, nil)
	require.NoError(t, err)
	untouched, err := services.NewScenarioExportService(db).ExportAsJSON(lab.ID)
	require.NoError(t, err)
	assert.Nil(t, untouched.Topology, "a lab as created exports as before")

	r := labTopologyRouter(t, db, "admin-1", administrator)
	w := callTemplates(t, r, http.MethodPatch, ems.ResourceBasePath("ScenarioMachine")+"/"+lab.MainMachine().ID.String(), map[string]any{"name": "gateway"})
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	require.NoError(t, db.Model(&models.ScenarioStep{}).Where("scenario_id = ?", lab.ID).Update("machine", "gateway").Error)

	exported, err := services.NewScenarioExportService(db).ExportAsJSON(lab.ID)
	require.NoError(t, err)
	require.NotNil(t, exported.Topology)
	raw, err := json.Marshal(exported)
	require.NoError(t, err)
	var reimport dto.SeedScenarioInput
	require.NoError(t, json.Unmarshal(raw, &reimport))
	reimport.Title = "Solo lab again"
	copied, _, err := seeder.SeedScenario(reimport, "admin-1", administrator, nil)
	require.NoError(t, err)
	var main models.ScenarioMachine
	require.NoError(t, db.First(&main, "scenario_id = ? AND \"order\" = 0", copied.ID).Error)
	assert.Equal(t, "gateway", main.Name)
}

// A file names a public template; when two answer to that name, the import
// refuses rather than pick one.
func TestLabTopology_Import_TwoPublicTemplatesOneName_Refused(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db) // "public-router"
	require.NoError(t, db.Create(&models.MachineTemplate{Name: "public-router", Title: "Router v2", IsPublic: true, InstanceType: "m",
		Ports: []models.MachinePort{{Name: "wan"}, {Name: "lan"}}}).Error)

	_, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), "admin-1", administrator, nil)

	var contentErr *services.ScenarioContentError
	require.ErrorAs(t, err, &contentErr)
	assert.Contains(t, contentErr.Error(), `"public-router"`)
	assert.Zero(t, countLabRows(t, db, &models.Scenario{}))
}

// With the switch off, a file may still name and place the main machine; the
// lab's stored network stays as it is, never wiped.
func TestLabTopology_Reimport_SwitchOff_KeepsTheStoredNetwork(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	seeder := services.NewScenarioSeedService(db)
	lab, _, err := seeder.SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)
	before := labNetwork(t, db, lab.ID)
	require.NoError(t, db.Model(&configModels.Feature{}).Where("key = ?", terminalServices.MultiMachineLabsFeatureKey).Update("enabled", false).Error)

	mainOnly := networkLabInput()
	mainOnly.Topology = &dto.SeedTopologyInput{Machines: []dto.SeedLabMachineInput{{Name: "admin", Order: 0, X: 99}}}
	_, _, err = seeder.SeedScenario(mainOnly, "admin-1", administrator, nil)
	require.NoError(t, err)

	after := labNetwork(t, db, lab.ID)
	assert.Equal(t, 99.0, after.Machines[0].X, "the main machine is placed")
	assert.Equal(t, before.Machines[1:], after.Machines[1:])
	assert.ElementsMatch(t, before.Switches, after.Switches)
	assert.ElementsMatch(t, before.Cables, after.Cables)
}

// The block lists switches by name and cables by machine then port, so the
// same lab always exports the same file.
func TestLabTopology_Export_SortsSwitchesAndCables(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	input := networkLabInput()
	slices.Reverse(input.Topology.Switches)
	slices.Reverse(input.Topology.Cables)
	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)
	require.NoError(t, err)

	got := labNetwork(t, db, lab.ID)

	assert.Equal(t, []string{"lan", "wan"}, []string{got.Switches[0].Name, got.Switches[1].Name})
	var ends []string
	for _, cable := range got.Cables {
		ends = append(ends, cable.Machine+":"+cable.Port)
	}
	assert.Equal(t, []string{"admin:eth0", "client:eth1", "router:lan", "router:wan"}, ends)
}

// A network's other machines are picked templates: importing one takes the
// right to author templates in the target organization. A single-machine lab
// does not.
func TestLabTopology_Import_WithoutTheTemplateAuthoringRight_Refused(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	author, orgID := seedLabAuthorWithoutTemplateRight(t, db)
	seeder := services.NewScenarioSeedService(db)

	_, _, err := seeder.SeedScenario(networkLabInput(), author, []string{"member"}, &orgID)
	require.ErrorIs(t, err, services.ErrLabTopologyRefused)
	assert.Zero(t, countLabRows(t, db, &models.Scenario{}))

	_, _, err = seeder.SeedScenario(dto.SeedScenarioInput{Title: "Solo", InstanceType: "s", Steps: []dto.SeedStepInput{{Title: "One"}}},
		author, []string{"member"}, &orgID)
	assert.NoError(t, err, "a single-machine lab needs no template right")
}

// The archive carries the main machine's ports too (extensions.ocf.ports).
func TestLabTopology_MainMachinePorts_ArchiveExportThenImport(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	input := networkLabInput()
	input.Ports = []models.MachinePort{{Name: "eth0"}, {Name: "mgmt0", Role: "mgmt"}}
	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)
	require.NoError(t, err)

	zipBytes, _, err := services.NewScenarioExportService(db).ExportAsArchive(lab.ID)
	require.NoError(t, err)
	org := uuid.New()
	imported, err := services.NewScenarioImporterService(db).ImportFromDirectory(extractArchiveForTest(t, zipBytes), "admin-1", administrator, &org, "upload")
	require.NoError(t, err)

	assert.Equal(t, input.Ports, reloadTemplate(t, db, labTemplateID(t, db, imported.ID)).Ports)
	assert.ElementsMatch(t, labNetwork(t, db, lab.ID).Cables, labNetwork(t, db, imported.ID).Cables)
}

// A file's machine on a public template leaves the template as it is, its
// recipe first: its prepared builds go by that name.
func TestLabTopology_Import_PublicTemplate_KeepsItsRecipe(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	var router models.MachineTemplate
	require.NoError(t, db.First(&router, "name = ?", "public-router").Error)
	require.NoError(t, models.ReplaceTemplateImages(db, router.ID, router.ID, []models.ScenarioInstanceType{{InstanceType: "debian", OsType: "deb"}}))
	before := reloadTemplate(t, db, router.ID)

	_, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), "admin-1", administrator, nil)

	require.NoError(t, err)
	assert.Equal(t, before, reloadTemplate(t, db, router.ID))
}
