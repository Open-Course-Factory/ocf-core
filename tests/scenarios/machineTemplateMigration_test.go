package scenarios_test

// Pins MigrateScenarioMachineTemplates, the startup migration that gives every
// lab created before machine templates a template of its own, built from the
// machine columns the scenarios table still carries.

import (
	"fmt"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/initialization"
	"soli/formations/src/scenarios/models"
)

// legacyScenario is the scenarios table as the code before machine templates
// created it: the machine columns with the tags they had on origin/main,
// instance_type NOT NULL with no default among them. The current models are
// migrated over it, as AutoMigrate does on an upgraded database, which leaves
// these columns in place.
type legacyScenario struct {
	entityManagementModels.BaseModel
	Name             string `gorm:"type:varchar(255);not null;index"`
	Title            string `gorm:"type:varchar(500);not null"`
	InstanceType     string `gorm:"type:varchar(255);not null"`
	Hostname         string `gorm:"type:varchar(63)"`
	ShellPrompt      string `gorm:"type:text"`
	OsType           string `gorm:"type:varchar(50)"`
	RequiredFeatures string `gorm:"type:text"`
	MachineApps      string `gorm:"type:text"`
	MachineDisplay   string `gorm:"type:varchar(20);default:'terminal'"`
	MachineBoot      string `gorm:"type:text"`
	BuildFeatures    string `gorm:"type:text"`
	SessionUser      *int
	SetupScript      string `gorm:"type:text"`
}

func (legacyScenario) TableName() string { return "scenarios" }

// legacyScenarioWithoutRecentColumns is a database that skipped the releases
// adding the browser machine and prompt columns.
type legacyScenarioWithoutRecentColumns struct {
	entityManagementModels.BaseModel
	Name         string `gorm:"type:varchar(255);not null;index"`
	Title        string `gorm:"type:varchar(500);not null"`
	InstanceType string `gorm:"type:varchar(255);not null"`
}

func (legacyScenarioWithoutRecentColumns) TableName() string { return "scenarios" }

func upgradeFrom(t *testing.T, db *gorm.DB, legacy any) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(legacy))
	migrateCurrentModels(t, db)
}

// migrateCurrentModels migrates the models as startup does: the legacy
// scenarios.machine_template_id kept for the migrations that read it.
func migrateCurrentModels(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&models.MachineTemplate{}, &models.Scenario{}, &models.ScenarioMachine{}, &models.ScenarioSwitch{}, &models.ScenarioCable{}, &models.ScenarioInstanceType{}))
	require.NoError(t, initialization.KeepLegacyScenarioTemplateColumn(db))
}

// moveMachines runs the startup moves in their order: the legacy machine
// columns into a template, then the template into the lab's main machine.
func moveMachines(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, initialization.MigrateScenarioMachineTemplates(db))
	require.NoError(t, initialization.MigrateLabMainMachines(db))
}

func memorySQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", uuid.NewString())), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

// postgresSchema opens PostgreSQL on a schema of its own, and skips when no
// server answers. The schema is this test process's: two worktrees running
// these tests on one database at once would otherwise drop each other's
// tables.
func postgresSchema(t *testing.T) *gorm.DB {
	t.Helper()
	env := func(key, def string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}
	schema := fmt.Sprintf("machine_template_migration_test_%d", os.Getpid())
	dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable connect_timeout=5 search_path=%s",
		env("POSTGRES_HOST", "localhost"), env("POSTGRES_PORT", "5432"), env("POSTGRES_USER", "postgres"),
		env("POSTGRES_PASSWORD", "postgres"), env("POSTGRES_DB", "ocf_test"), schema)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Skipf("PostgreSQL not available: %v", err)
	}
	sqlDB, err := db.DB()
	require.NoError(t, err)
	if err := sqlDB.Ping(); err != nil {
		t.Skipf("PostgreSQL ping failed: %v", err)
	}
	require.NoError(t, db.Exec("DROP SCHEMA IF EXISTS "+schema+" CASCADE").Error)
	require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		db.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE")
		_ = sqlDB.Close()
	})
	return db
}

// insertLegacyScenario writes a scenario row the way the code before machine
// templates did: machine columns on the scenario, no template.
func insertLegacyScenario(t *testing.T, db *gorm.DB, name string, orgID *uuid.UUID, archived bool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	var archivedAt any
	if archived {
		archivedAt = "2026-01-02 03:04:05"
	}
	require.NoError(t, db.Exec(`INSERT INTO scenarios
		(id, name, title, description, created_by_id, organization_id, source_type, archived_at,
		 instance_type, os_type, hostname, shell_prompt, "session_user", required_features, build_features,
		 setup_script, machine_apps, machine_display, machine_boot)
		VALUES (?, ?, ?, ?, ?, ?, 'seed', ?, 'm', 'deb', 'web01', '$ ', 1000, '["network"]', '["docker"]',
		 'echo setup', '["nvim"]', 'desktop', '{"memory_mib":512}')`,
		id, name, "Title of "+name, "About "+name, "author-1", orgID, archivedAt).Error)
	return id
}

func runMachineTemplateMigrationContract(t *testing.T, db *gorm.DB) {
	orgID := uuid.New()
	active := insertLegacyScenario(t, db, "legacy-active", &orgID, false)
	archived := insertLegacyScenario(t, db, "legacy-archived", nil, true)
	image := models.ScenarioInstanceType{ScenarioID: active, InstanceType: "debian-13", Priority: 1}
	// The image row predates templates too: no machine_template_id.
	require.NoError(t, db.Exec("INSERT INTO scenario_instance_types (id, scenario_id, instance_type, priority) VALUES (?, ?, ?, ?)",
		uuid.New(), image.ScenarioID, image.InstanceType, image.Priority).Error)

	moveMachines(t, db)

	var scenario models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate.CompatibleInstanceTypes").First(&scenario, "id = ?", active).Error)
	machine, err := scenario.Template()
	require.NoError(t, err)
	assert.Equal(t, "m", machine.InstanceType)
	assert.Equal(t, "deb", machine.OsType)
	assert.Equal(t, "web01", machine.Hostname)
	assert.Equal(t, "$ ", machine.ShellPrompt)
	require.NotNil(t, machine.SessionUser)
	assert.Equal(t, 1000, *machine.SessionUser)
	assert.Equal(t, `["network"]`, machine.RequiredFeatures)
	assert.Equal(t, `["docker"]`, machine.BuildFeatures)
	assert.Equal(t, "echo setup", machine.SetupScript)
	assert.Equal(t, `["nvim"]`, machine.MachineApps)
	assert.Equal(t, "desktop", machine.MachineDisplay)
	assert.Equal(t, `{"memory_mib":512}`, machine.MachineBoot)
	require.Len(t, machine.CompatibleInstanceTypes, 1, "the lab's images move with its machine")
	assert.Equal(t, machine.ComputeRecipeHash(), machine.RecipeHash, "the recipe hash counts the images moved after the template")
	assert.Equal(t, "debian-13", machine.CompatibleInstanceTypes[0].InstanceType)

	var archivedScenario models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate").First(&archivedScenario, "id = ?", archived).Error)
	_, err = archivedScenario.Template()
	assert.NoError(t, err, "an archived lab gets its template too")

	var templates int64
	require.NoError(t, db.Model(&models.MachineTemplate{}).Count(&templates).Error)
	assert.Equal(t, int64(2), templates)

	moveMachines(t, db)

	var again int64
	require.NoError(t, db.Model(&models.MachineTemplate{}).Count(&again).Error)
	assert.Equal(t, templates, again, "a second run creates nothing")
	rereadID, err := models.MainMachineTemplateID(db, active)
	require.NoError(t, err)
	assert.Equal(t, machine.ID, rereadID, "a second run moves nothing")

	// The old instance_type column is NOT NULL and the code no longer writes
	// it: a lab created after the upgrade must still save.
	created := models.Scenario{Name: "after-upgrade", Title: "After upgrade", Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "s"})}
	require.NoError(t, db.Create(&created).Error, "a lab created after the upgrade must save")

	// Its legacy machine_template_id stays NULL: the next restart must still
	// see it has a machine, and make it no second template.
	moveMachines(t, db)
	var afterRestart int64
	require.NoError(t, db.Model(&models.MachineTemplate{}).Count(&afterRestart).Error)
	assert.Equal(t, templates+1, afterRestart, "a restart makes no template for a lab created after the upgrade")
}

func TestMigrateScenarioMachineTemplates_SQLite(t *testing.T) {
	db := memorySQLite(t)
	upgradeFrom(t, db, &legacyScenario{})
	runMachineTemplateMigrationContract(t, db)
}

func TestMigrateScenarioMachineTemplates_Postgres(t *testing.T) {
	db := postgresSchema(t)
	upgradeFrom(t, db, &legacyScenario{})
	runMachineTemplateMigrationContract(t, db)
}

// A database created after the move has no legacy columns: nothing to copy,
// and the migration must not fail on their absence.
func TestMigrateScenarioMachineTemplates_FreshDatabaseIsANoOp(t *testing.T) {
	db := memorySQLite(t)
	migrateCurrentModels(t, db)

	require.NoError(t, initialization.MigrateScenarioMachineTemplates(db))

	var templates int64
	require.NoError(t, db.Model(&models.MachineTemplate{}).Count(&templates).Error)
	assert.Zero(t, templates)
}

// A database that skipped the release adding a machine column has the others
// only: the missing one reads as empty instead of failing the whole move.
func TestMigrateScenarioMachineTemplates_MissingLegacyColumnReadsAsEmpty(t *testing.T) {
	db := memorySQLite(t)
	upgradeFrom(t, db, &legacyScenarioWithoutRecentColumns{})
	id := uuid.New()
	require.NoError(t, db.Exec("INSERT INTO scenarios (id, name, title, instance_type) VALUES (?, 'old-lab', 'Old lab', 'xl')", id).Error)

	moveMachines(t, db)

	var scenario models.Scenario
	require.NoError(t, db.Preload("Machines.MachineTemplate").First(&scenario, "id = ?", id).Error)
	machine, err := scenario.Template()
	require.NoError(t, err)
	assert.Equal(t, "xl", machine.InstanceType)
	assert.Empty(t, machine.ShellPrompt)
}

// A move that fails is reported, so that startup stops on it instead of
// serving labs without their machine.
func TestMigrateScenarioMachineTemplates_FailureIsReturned(t *testing.T) {
	db := memorySQLite(t)
	upgradeFrom(t, db, &legacyScenario{})
	require.NoError(t, db.Exec("INSERT INTO scenarios (id, name, title, instance_type) VALUES (?, 'old-lab', 'Old lab', 'xl')", uuid.New()).Error)
	require.NoError(t, db.Migrator().DropTable(&models.MachineTemplate{}))

	assert.Error(t, initialization.MigrateScenarioMachineTemplates(db))
}

// Templates made before they had an identity (by the move above, or by labs
// created while only the machine lived on them) take their lab's.
func runMachineTemplateIdentityBackfillContract(t *testing.T, db *gorm.DB) {
	orgID := uuid.New()
	anonymous := models.MachineTemplate{InstanceType: "s"}
	require.NoError(t, db.Create(&anonymous).Error)
	require.NoError(t, db.Exec("UPDATE machine_templates SET name = NULL, title = NULL WHERE id = ?", anonymous.ID).Error)
	require.NoError(t, db.Exec(`INSERT INTO scenarios (id, name, title, description, created_by_id, organization_id, source_type, machine_template_id, instance_type)
		VALUES (?, 'old-lab', 'Old lab', 'About it', 'author-1', ?, 'seed', ?, '')`, uuid.New(), orgID, anonymous.ID).Error)
	named := models.MachineTemplate{InstanceType: "s", Name: "kept", Title: "Kept"}
	require.NoError(t, db.Create(&named).Error)
	require.NoError(t, db.Exec(`INSERT INTO scenarios (id, name, title, source_type, machine_template_id, instance_type)
		VALUES (?, 'other-lab', 'Other lab', 'seed', ?, '')`, uuid.New(), named.ID).Error)

	require.NoError(t, initialization.MigrateLabMainMachines(db))
	require.NoError(t, initialization.BackfillMachineTemplateIdentity(db))
	require.NoError(t, initialization.BackfillMachineTemplateIdentity(db), "a second run is harmless")

	var got models.MachineTemplate
	require.NoError(t, db.First(&got, "id = ?", anonymous.ID).Error)
	assert.Equal(t, "old-lab", got.Name)
	assert.Equal(t, "Old lab", got.Title)
	assert.Equal(t, "About it", got.Description)
	assert.Equal(t, "author-1", got.CreatedByID)
	require.NotNil(t, got.OrganizationID)
	assert.Equal(t, orgID, *got.OrganizationID)
	assert.False(t, got.IsPublic)
	assert.Equal(t, models.MachineKindServer, got.Kind)
	assert.Equal(t, models.InstanceKindContainer, got.InstanceKind)

	var kept models.MachineTemplate
	require.NoError(t, db.First(&kept, "id = ?", named.ID).Error)
	assert.Equal(t, "kept", kept.Name, "a template with a name keeps it")
}

func TestBackfillMachineTemplateIdentity_SQLite(t *testing.T) {
	db := memorySQLite(t)
	upgradeFrom(t, db, &legacyScenario{})
	runMachineTemplateIdentityBackfillContract(t, db)
}

func TestBackfillMachineTemplateIdentity_Postgres(t *testing.T) {
	db := postgresSchema(t)
	upgradeFrom(t, db, &legacyScenario{})
	runMachineTemplateIdentityBackfillContract(t, db)
}

// Before machine templates an image belonged to a lab, with a foreign key to
// it. A template's own image names no lab, and an image a shared template
// keeps must not go when the lab that added it is deleted.
func TestDropLabImageForeignKey_Postgres(t *testing.T) {
	db := postgresSchema(t)
	upgradeFrom(t, db, &legacyScenario{})
	require.NoError(t, db.Exec(`ALTER TABLE scenario_instance_types ADD CONSTRAINT fk_scenarios_compatible_instance_types
		FOREIGN KEY (scenario_id) REFERENCES scenarios(id) ON UPDATE CASCADE ON DELETE CASCADE`).Error)
	template := models.MachineTemplate{InstanceType: "s"}
	require.NoError(t, db.Create(&template).Error)

	require.NoError(t, initialization.DropLabImageForeignKey(db))
	require.NoError(t, initialization.DropLabImageForeignKey(db), "a second run is harmless")

	image := models.ScenarioInstanceType{MachineTemplateID: &template.ID, InstanceType: "alpine-3"}
	assert.NoError(t, db.Create(&image).Error, "a template's own image names no lab")
}

func TestDropLabImageForeignKey_FreshDatabaseIsANoOp(t *testing.T) {
	db := memorySQLite(t)
	migrateCurrentModels(t, db)
	assert.NoError(t, initialization.DropLabImageForeignKey(db))
}

// legacyMachineTemplate is machine_templates before LabOwned: every row in it
// was made for one lab.
type legacyMachineTemplate struct {
	entityManagementModels.BaseModel
	InstanceType string `gorm:"type:varchar(255);not null"`
}

func (legacyMachineTemplate) TableName() string { return "machine_templates" }

func runMarkExistingTemplatesLabOwnedContract(t *testing.T, db *gorm.DB) {
	require.NoError(t, db.AutoMigrate(&legacyMachineTemplate{}))
	existing := legacyMachineTemplate{InstanceType: "s"}
	require.NoError(t, db.Create(&existing).Error)

	require.NoError(t, initialization.MarkExistingTemplatesLabOwned(db))
	require.NoError(t, db.AutoMigrate(&models.MachineTemplate{}))
	standalone := models.MachineTemplate{Name: "org-router", InstanceType: "s"}
	require.NoError(t, db.Create(&standalone).Error)
	require.NoError(t, initialization.MarkExistingTemplatesLabOwned(db), "a second run is harmless")

	assert.True(t, reloadTemplate(t, db, existing.ID).LabOwned, "every template before LabOwned was a lab's own")
	assert.False(t, reloadTemplate(t, db, standalone.ID).LabOwned, "a later template keeps its own answer")
}

func TestMarkExistingTemplatesLabOwned_SQLite(t *testing.T) {
	runMarkExistingTemplatesLabOwnedContract(t, memorySQLite(t))
}

func TestMarkExistingTemplatesLabOwned_Postgres(t *testing.T) {
	runMarkExistingTemplatesLabOwnedContract(t, postgresSchema(t))
}

func TestMarkExistingTemplatesLabOwned_NoTableYetIsANoOp(t *testing.T) {
	assert.NoError(t, initialization.MarkExistingTemplatesLabOwned(memorySQLite(t)))
}

// Only the templates step 1 made, nobody's and nowhere's, take a lab's
// identity: a template someone made keeps its organization and author.
func TestBackfillMachineTemplateIdentity_TemplateSomeoneMade_Untouched(t *testing.T) {
	db := freshTestDB(t)
	teacher, orgID := seedTemplateAuthor(t, db, "teacher", false)
	platform := models.MachineTemplate{InstanceType: "s", IsPublic: true, CreatedByID: "admin-1",
		Kind: models.MachineKindServer, InstanceKind: models.InstanceKindContainer}
	require.NoError(t, db.Create(&platform).Error)
	lab := makeScenario(t, db, "org-lab", teacher, &orgID, false)
	pointLabAt(t, db, lab, platform.ID)

	require.NoError(t, initialization.BackfillMachineTemplateIdentity(db))

	got := reloadTemplate(t, db, platform.ID)
	assert.Nil(t, got.OrganizationID)
	assert.Equal(t, "admin-1", got.CreatedByID)
	assert.Empty(t, got.Name)
}
