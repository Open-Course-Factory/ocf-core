package scenarios_test

// A lab's machines are ScenarioMachine rows; the main one (order 0) is where
// the lab's machine template is read from, and the only place it is written.

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	ems "soli/formations/src/entityManagement/entityManagementService"
	emsServices "soli/formations/src/entityManagement/services"
	"soli/formations/src/initialization"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func TestCreateLab_GetsItsMainMachineNamedAfterTheHostname(t *testing.T) {
	db := freshTestDB(t)
	lab := models.Scenario{Name: "named-lab", Title: "Named", CreatedByID: "creator-1",
		Machines: []models.ScenarioMachine{{MachineTemplate: &models.MachineTemplate{InstanceType: "s", Hostname: "web01"}}}}
	require.NoError(t, db.Create(&lab).Error)

	var machines []models.ScenarioMachine
	require.NoError(t, db.Preload("MachineTemplate").Where("scenario_id = ?", lab.ID).Find(&machines).Error)
	require.Len(t, machines, 1)
	assert.Equal(t, "web01", machines[0].Name)
	assert.Equal(t, 0, machines[0].Order)
	assert.Equal(t, "web01", machines[0].MachineTemplate.Hostname)
}

// insertLabOnTemplate writes a lab the way the code before lab machines did:
// pointing at its template through scenarios.machine_template_id.
func insertLabOnTemplate(t *testing.T, db *gorm.DB, name, hostname string, deleted bool) (uuid.UUID, uuid.UUID) {
	t.Helper()
	template := models.MachineTemplate{InstanceType: "s", Hostname: hostname}
	require.NoError(t, db.Create(&template).Error)
	labID := uuid.New()
	var deletedAt any
	if deleted {
		deletedAt = "2026-01-02 03:04:05"
	}
	require.NoError(t, db.Exec(`INSERT INTO scenarios (id, name, title, source_type, machine_template_id, deleted_at)
		VALUES (?, ?, ?, 'seed', ?, ?)`, labID, name, "Title of "+name, template.ID, deletedAt).Error)
	return labID, template.ID
}

func runLabMainMachineMigrationContract(t *testing.T, db *gorm.DB) {
	migrateCurrentModels(t, db)
	web, webTemplate := insertLabOnTemplate(t, db, "web-lab", "Web01", false)
	bare, _ := insertLabOnTemplate(t, db, "bare-lab", "", false)
	odd, _ := insertLabOnTemplate(t, db, "odd-lab", "not_a_hostname", false)
	gone, _ := insertLabOnTemplate(t, db, "gone-lab", "old", true)

	require.NoError(t, initialization.MigrateLabMainMachines(db))
	require.NoError(t, initialization.MigrateLabMainMachines(db), "a second run is harmless")

	var machines []models.ScenarioMachine
	require.NoError(t, db.Find(&machines).Error)
	require.Len(t, machines, 4, "one main machine per lab, soft-deleted labs included, none added by the second run")
	byLab := map[uuid.UUID]models.ScenarioMachine{}
	for _, m := range machines {
		byLab[m.ScenarioID] = m
	}
	assert.Equal(t, "web01", byLab[web].Name, "named after the template's hostname, lowercased")
	assert.Equal(t, webTemplate, byLab[web].MachineTemplateID)
	assert.Equal(t, models.MainMachineOrder, byLab[web].Order)
	assert.Equal(t, models.DefaultMainMachineName, byLab[bare].Name)
	assert.Equal(t, models.DefaultMainMachineName, byLab[odd].Name, "a hostname that is no DNS label")
	assert.Equal(t, "old", byLab[gone].Name)

	var lab models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate").First(&lab, "id = ?", web).Error)
	template, err := lab.Template()
	require.NoError(t, err)
	assert.Equal(t, webTemplate, template.ID, "the lab's template is read from its main machine")
}

func TestMigrateLabMainMachines_SQLite(t *testing.T) {
	runLabMainMachineMigrationContract(t, memorySQLite(t))
}

func TestMigrateLabMainMachines_Postgres(t *testing.T) {
	runLabMainMachineMigrationContract(t, postgresSchema(t))
}

// A list that reads only the main machine loads only it, with its template.
func TestWithMainMachine_LoadsTheMainMachineAlone(t *testing.T) {
	db := freshTestDB(t)
	enableNetworkLabs(t, db)
	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(networkLabInput(), "admin-1", administrator, nil)
	require.NoError(t, err)

	var loaded models.Scenario
	require.NoError(t, db.Scopes(models.WithMainMachine).First(&loaded, "id = ?", lab.ID).Error)

	require.Len(t, loaded.Machines, 1)
	assert.Equal(t, models.MainMachineOrder, loaded.Machines[0].Order)
	assert.NotNil(t, loaded.MainTemplate())
}

// ?include=* preloads every association and still the registration's nested
// defaults: a lab read that way has its machine's template.
func TestScenarioRead_IncludeEverything_KeepsTheMachineTemplate(t *testing.T) {
	db := freshTestDB(t)
	original := ems.GlobalEntityRegistrationService
	ems.GlobalEntityRegistrationService = ems.NewEntityRegistrationService()
	t.Cleanup(func() { ems.GlobalEntityRegistrationService = original })
	scenarioRegistration.RegisterScenario(ems.GlobalEntityRegistrationService)
	lab := makeScenario(t, db, "include-all", "creator-1", nil, false)

	service := emsServices.NewGenericService(db, nil)
	entity, err := service.GetEntity(lab.ID, service.GetEntityModelInterface("Scenario"), "Scenario", []string{"*"})
	require.NoError(t, err)

	loaded := entity.(*models.Scenario)
	require.NotNil(t, loaded.MainMachine())
	assert.NotNil(t, loaded.MainTemplate(), "the main machine's template is loaded")
}
