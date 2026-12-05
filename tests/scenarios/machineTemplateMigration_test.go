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

	"soli/formations/src/initialization"
	"soli/formations/src/scenarios/models"
)

// legacyMachineColumns are the scenarios columns as production has them,
// left behind by AutoMigrate after the fields moved to the template.
var legacyMachineColumns = map[string]string{
	"instance_type":     "VARCHAR(255)",
	"os_type":           "VARCHAR(50)",
	"hostname":          "VARCHAR(63)",
	"shell_prompt":      "TEXT",
	"session_user":      "BIGINT",
	"required_features": "TEXT",
	"build_features":    "TEXT",
	"setup_script":      "TEXT",
	"machine_apps":      "TEXT",
	"machine_display":   "VARCHAR(20)",
	"machine_boot":      "TEXT",
}

func migratedScenarioTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&models.MachineTemplate{}, &models.Scenario{}, &models.ScenarioInstanceType{}))
	for column, sqlType := range legacyMachineColumns {
		require.NoError(t, db.Exec(fmt.Sprintf(`ALTER TABLE scenarios ADD COLUMN "%s" %s`, column, sqlType)).Error)
	}
}

func machineTemplateMigrationSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", uuid.NewString())), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	migratedScenarioTables(t, db)
	return db
}

// machineTemplateMigrationPostgres runs the same migration on PostgreSQL, in
// a schema of its own, and skips when no server answers.
func machineTemplateMigrationPostgres(t *testing.T) *gorm.DB {
	t.Helper()
	env := func(key, def string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}
	schema := "machine_template_migration_test"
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
	migratedScenarioTables(t, db)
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

	initialization.MigrateScenarioMachineTemplates(db)

	var scenario models.Scenario
	require.NoError(t, db.Preload("MachineTemplate.CompatibleInstanceTypes").First(&scenario, "id = ?", active).Error)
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
	assert.Equal(t, "legacy-active", machine.Name)
	assert.Equal(t, "Title of legacy-active", machine.Title)
	assert.Equal(t, "author-1", machine.CreatedByID)
	require.NotNil(t, machine.OrganizationID)
	assert.Equal(t, orgID, *machine.OrganizationID)
	assert.False(t, machine.IsPublic)
	require.Len(t, machine.CompatibleInstanceTypes, 1, "the lab's images move with its machine")
	assert.Equal(t, "debian-13", machine.CompatibleInstanceTypes[0].InstanceType)

	var archivedScenario models.Scenario
	require.NoError(t, db.Preload("MachineTemplate").First(&archivedScenario, "id = ?", archived).Error)
	_, err = archivedScenario.Template()
	assert.NoError(t, err, "an archived lab gets its template too")

	var templates int64
	require.NoError(t, db.Model(&models.MachineTemplate{}).Count(&templates).Error)
	assert.Equal(t, int64(2), templates)

	initialization.MigrateScenarioMachineTemplates(db)

	var again int64
	require.NoError(t, db.Model(&models.MachineTemplate{}).Count(&again).Error)
	assert.Equal(t, templates, again, "a second run creates nothing")
	var reread models.Scenario
	require.NoError(t, db.First(&reread, "id = ?", active).Error)
	assert.Equal(t, scenario.MachineTemplateID, reread.MachineTemplateID, "a second run moves nothing")
}

func TestMigrateScenarioMachineTemplates_SQLite(t *testing.T) {
	runMachineTemplateMigrationContract(t, machineTemplateMigrationSQLite(t))
}

func TestMigrateScenarioMachineTemplates_Postgres(t *testing.T) {
	runMachineTemplateMigrationContract(t, machineTemplateMigrationPostgres(t))
}

// A database created after the move has no legacy columns: nothing to copy,
// and the migration must not fail on their absence.
func TestMigrateScenarioMachineTemplates_FreshDatabaseIsANoOp(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", uuid.NewString())), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.MachineTemplate{}, &models.Scenario{}, &models.ScenarioInstanceType{}))

	initialization.MigrateScenarioMachineTemplates(db)

	var templates int64
	require.NoError(t, db.Model(&models.MachineTemplate{}).Count(&templates).Error)
	assert.Zero(t, templates)
}

// A database that skipped the release adding a machine column has the others
// only: the missing one reads as empty instead of failing the whole move.
func TestMigrateScenarioMachineTemplates_MissingLegacyColumnReadsAsEmpty(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", uuid.NewString())), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.MachineTemplate{}, &models.Scenario{}, &models.ScenarioInstanceType{}))
	require.NoError(t, db.Exec("ALTER TABLE scenarios ADD COLUMN instance_type VARCHAR(255)").Error)
	id := uuid.New()
	require.NoError(t, db.Exec("INSERT INTO scenarios (id, name, title, instance_type) VALUES (?, 'old-lab', 'Old lab', 'xl')", id).Error)

	initialization.MigrateScenarioMachineTemplates(db)

	var scenario models.Scenario
	require.NoError(t, db.Preload("MachineTemplate").First(&scenario, "id = ?", id).Error)
	machine, err := scenario.Template()
	require.NoError(t, err)
	assert.Equal(t, "xl", machine.InstanceType)
	assert.Empty(t, machine.ShellPrompt)
}
