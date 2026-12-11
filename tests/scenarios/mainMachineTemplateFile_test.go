package scenarios_test

// A lab file can put the main machine on a public template, as any other, and
// say what the lab adds to each machine.

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	configModels "soli/formations/src/configuration/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"
)

// workstationLabInput is networkLabInput with its main machine on the public
// "workstation" template, and additions to the main machine and the router.
func workstationLabInput(t *testing.T, db *gorm.DB) (dto.SeedScenarioInput, models.MachineTemplate) {
	t.Helper()
	enableNetworkLabs(t, db)
	workstation := models.MachineTemplate{Name: "workstation", Title: "Workstation", IsPublic: true, InstanceType: "s", OsType: "deb", Hostname: "poste",
		SetupScript: "echo workstation", Prebuild: true, CompatibleInstanceTypes: []models.ScenarioInstanceType{{InstanceType: "debian", OsType: "deb"}}}
	require.NoError(t, db.Create(&workstation).Error)
	input := networkLabInput()
	input.InstanceType, input.Hostname = "", ""
	input.Topology.Machines[0].Template = "workstation"
	input.Topology.Machines[0].SetupScript = "echo added-to-main"
	input.Topology.Machines[1].SetupScript = "echo added-to-router"
	return input, reloadTemplate(t, db, workstation.ID)
}

func labMachines(t *testing.T, db *gorm.DB, labID uuid.UUID) []models.ScenarioMachine {
	t.Helper()
	var machines []models.ScenarioMachine
	require.NoError(t, db.Where("scenario_id = ?", labID).Order(`"order"`).Find(&machines).Error)
	return machines
}

func TestLabFile_MainMachineOnATemplate_NewLab(t *testing.T) {
	db := freshTestDB(t)
	input, workstation := workstationLabInput(t, db)

	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)

	require.NoError(t, err)
	machines := labMachines(t, db, lab.ID)
	require.Len(t, machines, 3)
	assert.Equal(t, workstation.ID, machines[0].MachineTemplateID)
	assert.Equal(t, "admin", machines[0].Name)
	assert.Equal(t, []string{"echo added-to-main", "echo added-to-router", ""}, []string{machines[0].SetupScript, machines[1].SetupScript, machines[2].SetupScript})
	assert.Equal(t, workstation, reloadTemplate(t, db, workstation.ID), "the shared template is left as it is")
	require.NotNil(t, lab.MainTemplate(), "the answer reads the machine")
	assert.Equal(t, "workstation", lab.MainTemplate().Name)
}

// A re-import moves the main machine to the template, then back to a machine
// of the file's own; neither writes a template it does not own.
func TestLabFile_Reimport_MainMachineMovesToTheTemplateAndBack(t *testing.T) {
	db := freshTestDB(t)
	onTemplate, workstation := workstationLabInput(t, db)
	seeder := services.NewScenarioSeedService(db)
	lab, _, err := seeder.SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)
	own := reloadTemplate(t, db, labTemplateID(t, db, lab.ID))

	_, updated, err := seeder.SeedScenario(onTemplate, "admin-1", administrator, nil)
	require.NoError(t, err)
	require.True(t, updated)
	assert.Equal(t, workstation.ID, labTemplateID(t, db, lab.ID))
	assert.Equal(t, "echo added-to-main", labMachines(t, db, lab.ID)[0].SetupScript)
	assert.Equal(t, own, reloadTemplate(t, db, own.ID), "the one it leaves stays, unused")

	_, _, err = seeder.SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)
	assert.NotEqual(t, workstation.ID, labTemplateID(t, db, lab.ID))
	assert.Empty(t, labMachines(t, db, lab.ID)[0].SetupScript, "the file's topology says no addition")
	assert.Equal(t, workstation, reloadTemplate(t, db, workstation.ID))
}

func TestLabFile_MainMachineOnATemplate_ExportThenImport(t *testing.T) {
	for _, format := range []string{"json", "archive"} {
		t.Run(format, func(t *testing.T) {
			db := freshTestDB(t)
			input, workstation := workstationLabInput(t, db)
			lab, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)
			require.NoError(t, err)
			exporter, org := services.NewScenarioExportService(db), uuid.New()

			var copied *models.Scenario
			if format == "json" {
				exported, exportErr := exporter.ExportAsJSON(lab.ID)
				require.NoError(t, exportErr)
				assert.Empty(t, exported.SetupScript, "the template's own machine is not the file's")
				raw, _ := json.Marshal(exported)
				var reimport dto.SeedScenarioInput
				require.NoError(t, json.Unmarshal(raw, &reimport))
				copied, _, err = services.NewScenarioSeedService(db).SeedScenario(reimport, "admin-1", administrator, &org)
			} else {
				zipBytes, _, exportErr := exporter.ExportAsArchive(lab.ID)
				require.NoError(t, exportErr)
				copied, err = services.NewScenarioImporterService(db).ImportFromDirectory(extractArchiveForTest(t, zipBytes), "admin-1", administrator, &org, "upload")
			}

			require.NoError(t, err)
			before, after := labNetwork(t, db, lab.ID), labNetwork(t, db, copied.ID)
			assert.Equal(t, before, after)
			assert.Equal(t, input.Topology.Machines[:2], after.Machines[:2])
			assert.Equal(t, workstation.ID, labTemplateID(t, db, copied.ID))
		})
	}
}

// An archive keeps its scripts in files: the lab's own setup script is what it
// adds to its main machine's template.
func TestLabFile_MainMachineOnATemplate_TheFilesSetupScriptIsTheAddition(t *testing.T) {
	db := freshTestDB(t)
	input, _ := workstationLabInput(t, db)
	input.SetupScript, input.Topology.Machines[0].SetupScript = "echo from-the-file", ""

	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)

	require.NoError(t, err)
	assert.Equal(t, "echo from-the-file", labMachines(t, db, lab.ID)[0].SetupScript)
	assert.Empty(t, input.Topology.Machines[0].SetupScript, "the caller's input is its own")
}

// A lab of one machine, on a template and on no switch.
func TestLabFile_LoneMachineOnATemplate_ExportThenImport(t *testing.T) {
	db := freshTestDB(t)
	_, workstation := workstationLabInput(t, db)
	require.NoError(t, db.Model(&configModels.Feature{}).Where("key = ?", terminalServices.MultiMachineLabsFeatureKey).Update("enabled", false).Error)
	seeder := services.NewScenarioSeedService(db)
	lab, _, err := seeder.SeedScenario(dto.SeedScenarioInput{Title: "Solo", Steps: []dto.SeedStepInput{{Title: "One"}},
		Topology: &dto.SeedTopologyInput{Machines: []dto.SeedLabMachineInput{{Name: "poste", Template: "workstation"}}}}, "admin-1", administrator, nil)
	require.NoError(t, err)

	exported, err := services.NewScenarioExportService(db).ExportAsJSON(lab.ID)

	require.NoError(t, err)
	require.NotNil(t, exported.Topology)
	assert.Equal(t, []dto.SeedLabMachineInput{{Name: "poste", Template: "workstation"}}, exported.Topology.Machines)
	assert.Equal(t, workstation.ID, labTemplateID(t, db, lab.ID))
}

func TestLabFile_MainMachineOnATemplate_Refused(t *testing.T) {
	for name, spoil := range map[string]func(*dto.SeedScenarioInput){
		"an unknown template":      func(in *dto.SeedScenarioInput) { in.Topology.Machines[0].Template = "nowhere" },
		"a machine of its own too": func(in *dto.SeedScenarioInput) { in.Hostname = "mine" },
		"images of its own too":    func(in *dto.SeedScenarioInput) { in.CompatibleInstanceTypes = []string{"debian"} },
		"an inline machine": func(in *dto.SeedScenarioInput) {
			in.Topology.Machines[0].Machine = &dto.SeedMachineInput{InstanceType: "s"}
		},
		"two scripts for one":       func(in *dto.SeedScenarioInput) { in.SetupScript = "echo twice" },
		"a port the template lacks": func(in *dto.SeedScenarioInput) { in.Topology.Cables[3].Port = "eth7" },
	} {
		t.Run(name, func(t *testing.T) {
			db := freshTestDB(t)
			input, _ := workstationLabInput(t, db)
			spoil(&input)

			_, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)

			var contentErr *services.ScenarioContentError
			require.ErrorAs(t, err, &contentErr)
			assert.Zero(t, countLabRows(t, db, &models.Scenario{}))
		})
	}
}

// Each field the template says is named, so the author knows what to remove.
func TestLabFile_MainMachineOnATemplate_NamesTheFieldsToRemove(t *testing.T) {
	db := freshTestDB(t)
	input, _ := workstationLabInput(t, db)
	display, prompt, uid := models.ScenarioMachineDisplayDesktop, "$ ", 1000
	input.Hostname, input.OsType, input.ShellPrompt, input.SessionUser = "mine", "deb", &prompt, &uid
	input.CompatibleInstanceTypes, input.RequiredFeatures, input.BuildFeatures = []string{"debian"}, []string{"network"}, []string{"network"}
	input.Ports = []models.MachinePort{{Name: "eth0"}}
	input.MachineDisplay, input.MachineApps, input.MachineBoot = &display, []string{"htop"}, &models.LocalMachineBoot{}

	_, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)

	require.Error(t, err)
	for _, field := range []string{"hostname", "shell_prompt", "os_type", "session_user", "compatible_instance_types", "required_features",
		"build_features", "ports", "machine_display", "machine_apps", "machine_boot"} {
		assert.Contains(t, err.Error(), field)
	}
}

// Picking a template takes the right to author them, as in the editor, for a
// lab of one machine too.
func TestLabFile_MainMachineOnATemplate_WithoutTheAuthoringRight_Refused(t *testing.T) {
	db := freshTestDB(t)
	workstationLabInput(t, db)
	org := uuid.New()

	_, _, err := services.NewScenarioSeedService(db).SeedScenario(dto.SeedScenarioInput{Title: "Solo", Steps: []dto.SeedStepInput{{Title: "One"}},
		Topology: &dto.SeedTopologyInput{Machines: []dto.SeedLabMachineInput{{Name: "poste", Template: "workstation"}}}}, "someone", []string{"member"}, &org)

	require.ErrorIs(t, err, services.ErrLabTopologyRefused)
}

func TestDuplicateScenario_CopiesWhatTheLabAdds(t *testing.T) {
	db := freshTestDB(t)
	input, _ := workstationLabInput(t, db)
	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "admin-1", administrator, nil)
	require.NoError(t, err)

	copied, err := services.NewScenarioDuplicateService(db).DuplicateScenario(lab.ID, "admin-1", administrator, nil)

	require.NoError(t, err)
	assert.Equal(t, "echo added-to-main", labMachines(t, db, copied.ID)[0].SetupScript)
	assert.Equal(t, "echo added-to-router", labMachines(t, db, copied.ID)[1].SetupScript)
}
