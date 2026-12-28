package scenarios_test

import (
	"os"
	"testing"

	auditModels "soli/formations/src/audit/models"
	authModels "soli/formations/src/auth/models"
	configModels "soli/formations/src/configuration/models"
	groupModels "soli/formations/src/groups/models"
	orgModels "soli/formations/src/organizations/models"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	testTools "soli/formations/tests/testTools"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var sharedTestDB *gorm.DB

func TestMain(m *testing.M) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		panic("failed to open shared test DB: " + err.Error())
	}

	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)

	err = db.AutoMigrate(
		&models.ProjectFile{},
		&models.Scenario{}, &models.ScenarioMachine{}, &models.ScenarioSwitch{}, &models.ScenarioCable{},
		&models.ScenarioStep{},
		&models.ScenarioStepHint{},
		&models.ScenarioStepQuestion{},
		&models.ScenarioSession{},
		&models.ScenarioStepProgress{},
		&models.ScenarioFlag{},
		&models.ScenarioAssignment{},
		&models.LabPreparation{},
		&models.ParticipationArchive{},
		&models.ScenarioInstanceType{},
		&models.TemplateBuild{},
		&models.MachineTemplateBoot{},
		&models.MachineTemplateCategory{},
		&models.LabTag{},
		&models.LearningPath{},
		&models.LearningPathFollow{},
		&models.ScenarioTranslation{},
		&models.ScenarioStepTranslation{},
		&models.ScenarioLexiconEntry{},
		&models.ScenarioLexiconName{},
		&groupModels.ClassGroup{},
		&groupModels.GroupMember{},
		&terminalModels.Terminal{},
		&terminalModels.UserTerminalKey{},
		&terminalModels.LocalMachineRelayPool{},
		&terminalModels.LocalMachineRelay{},
		&terminalModels.ExposedPort{},
		&orgModels.Organization{},
		&orgModels.OrganizationMember{},
		&paymentModels.SubscriptionPlan{},
		&paymentModels.UserSubscription{},
		&paymentModels.OrganizationSubscription{},
		&paymentModels.OrganizationRolePlan{},
		&paymentModels.UsageMetrics{},
		&configModels.Feature{},
		&authModels.BlockedAccount{},
		&auditModels.AuditLog{},
	)
	if err != nil {
		panic("failed to migrate shared test DB: " + err.Error())
	}

	// Create partial unique index for active session dedup
	models.MigrateUniqueActiveSessionIndex(db)

	if err := testTools.CreateSessionBlocksTable(db); err != nil {
		panic("failed to create session_blocks: " + err.Error())
	}
	if err := testTools.CreateParticipantNetworkCutsTable(db); err != nil {
		panic("failed to create participant_network_cuts: " + err.Error())
	}

	sharedTestDB = db
	os.Exit(m.Run())
}

func freshTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	// Delete in reverse-dependency order to avoid FK issues
	sharedTestDB.Exec("DELETE FROM scenario_step_progress")
	sharedTestDB.Exec("DELETE FROM scenario_flags")
	sharedTestDB.Exec("DELETE FROM scenario_sessions")
	sharedTestDB.Exec("DELETE FROM scenario_assignments")
	sharedTestDB.Exec("DELETE FROM lab_preparations")
	sharedTestDB.Exec("DELETE FROM participation_archives")
	sharedTestDB.Exec("DELETE FROM scenario_instance_types")
	sharedTestDB.Exec("DELETE FROM scenario_step_questions")
	sharedTestDB.Exec("DELETE FROM scenario_step_hints")
	sharedTestDB.Exec("DELETE FROM scenario_lexicon_names")
	sharedTestDB.Exec("DELETE FROM scenario_lexicon_entries")
	sharedTestDB.Exec("DELETE FROM scenario_step_translations")
	sharedTestDB.Exec("DELETE FROM scenario_translations")
	sharedTestDB.Exec("DELETE FROM scenario_steps")
	sharedTestDB.Exec("DELETE FROM scenario_cables")
	sharedTestDB.Exec("DELETE FROM scenario_switches")
	sharedTestDB.Exec("DELETE FROM scenario_machines")
	sharedTestDB.Exec("DELETE FROM scenarios")
	sharedTestDB.Exec("DELETE FROM machine_templates")
	sharedTestDB.Exec("DELETE FROM template_builds")
	sharedTestDB.Exec("DELETE FROM machine_template_boots")
	sharedTestDB.Exec("DELETE FROM machine_template_categories")
	sharedTestDB.Exec("DELETE FROM lab_tags")
	sharedTestDB.Exec("DELETE FROM learning_path_follows")
	sharedTestDB.Exec("DELETE FROM learning_paths")
	sharedTestDB.Exec("DELETE FROM project_files")
	sharedTestDB.Exec("DELETE FROM group_members")
	sharedTestDB.Exec("DELETE FROM class_groups")
	sharedTestDB.Exec("DELETE FROM organization_members")
	sharedTestDB.Exec("DELETE FROM organizations")
	sharedTestDB.Exec("DELETE FROM exposed_ports")
	sharedTestDB.Exec("DELETE FROM terminals")
	sharedTestDB.Exec("DELETE FROM user_terminal_keys")
	sharedTestDB.Exec("DELETE FROM blocked_accounts")
	sharedTestDB.Exec("DELETE FROM session_blocks")
	sharedTestDB.Exec("DELETE FROM participant_network_cuts")
	sharedTestDB.Exec("DELETE FROM user_subscriptions")
	sharedTestDB.Exec("DELETE FROM organization_subscriptions")
	sharedTestDB.Exec("DELETE FROM organization_role_plans")
	sharedTestDB.Exec("DELETE FROM subscription_plans")
	sharedTestDB.Exec("DELETE FROM usage_metrics")
	sharedTestDB.Exec("DELETE FROM features")
	sharedTestDB.Exec("DELETE FROM local_machine_relays")
	sharedTestDB.Exec("DELETE FROM local_machine_relay_pools")
	sharedTestDB.Exec("DELETE FROM audit_logs")
	return sharedTestDB
}
