package initialization

import (
	"fmt"
	"log"
	"strings"

	scenarioModels "soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// legacyScenarioMachine is a scenarios row as the code before machine
// templates wrote it: the machine columns the struct no longer carries.
type legacyScenarioMachine struct {
	ID               uuid.UUID
	InstanceType     string
	OsType           string
	Hostname         string
	ShellPrompt      string
	SessionUser      *int
	RequiredFeatures string
	BuildFeatures    string
	SetupScript      string
	MachineApps      string
	MachineDisplay   string
	MachineBoot      string
}

// MigrateScenarioMachineTemplates gives every scenario without a machine
// template one of its own, copied from the legacy machine columns of its row,
// archived and soft-deleted scenarios included, then points each scenario's
// images at its template. The legacy columns are left in place, unread: they
// are the rollback path. Idempotent: a second run finds no scenario without a
// template and no image without one. An error leaves the labs without their
// machine, so the caller stops startup on it.
func MigrateScenarioMachineTemplates(db *gorm.DB) error {
	// A database created after the move has no legacy columns, and every
	// scenario in it got its template at creation.
	if !db.Migrator().HasColumn("scenarios", "instance_type") {
		return nil
	}
	if err := defaultLegacyInstanceType(db); err != nil {
		return fmt.Errorf("default the legacy scenarios.instance_type: %w", err)
	}
	var migrated int
	err := db.Transaction(func(tx *gorm.DB) error {
		var rows []legacyScenarioMachine
		if err := tx.Table("scenarios").Select(legacyScenarioMachineColumns(tx)).
			Where("machine_template_id IS NULL").Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			if err := giveScenarioItsTemplate(tx, row); err != nil {
				return err
			}
		}
		migrated = len(rows)
		return tx.Exec(`UPDATE scenario_instance_types SET machine_template_id =
			(SELECT machine_template_id FROM scenarios WHERE scenarios.id = scenario_instance_types.scenario_id)
			WHERE machine_template_id IS NULL`).Error
	})
	if err != nil {
		return fmt.Errorf("give scenarios their machine templates: %w", err)
	}
	if migrated > 0 {
		log.Printf("[MACHINE-TEMPLATE-MIGRATION] %d scenarios got a machine template", migrated)
	}
	return nil
}

// legacyInstanceTypeColumn is scenarios.instance_type as the code before
// machine templates declared it (NOT NULL), plus a default. SQLite cannot
// alter a column in place; GORM's migrator rebuilds the table from this.
type legacyInstanceTypeColumn struct {
	InstanceType string `gorm:"type:varchar(255);not null;default:''"`
}

func (legacyInstanceTypeColumn) TableName() string { return "scenarios" }

// defaultLegacyInstanceType gives the old NOT NULL scenarios.instance_type a
// default, so that inserting a lab, which no longer names it, succeeds. A
// default rather than dropping NOT NULL: a rollback's AutoMigrate would then
// meet NULLs in a column it declares NOT NULL. It is the only moved column
// declared NOT NULL without a default.
func defaultLegacyInstanceType(db *gorm.DB) error {
	if db.Name() == "postgres" {
		// GORM's Postgres AlterColumn changes the type, not the default.
		return db.Exec("ALTER TABLE scenarios ALTER COLUMN instance_type SET DEFAULT ''").Error
	}
	return db.Migrator().AlterColumn(&legacyInstanceTypeColumn{}, "InstanceType")
}

// legacyScenarioMachineColumns lists the columns to read, qualified with the
// table: session_user is a PostgreSQL keyword, and bare it reads the
// connection's user instead of the column. A machine column the database never
// had (it skipped the release that added it) is left out and reads as empty.
func legacyScenarioMachineColumns(tx *gorm.DB) string {
	columns := []string{"scenarios.id"}
	for _, column := range scenarioModels.MachineTemplateColumns {
		if tx.Migrator().HasColumn("scenarios", column) {
			columns = append(columns, "scenarios."+column)
		}
	}
	return strings.Join(columns, ", ")
}

func giveScenarioItsTemplate(tx *gorm.DB, row legacyScenarioMachine) error {
	template := scenarioModels.MachineTemplate{
		InstanceType:     row.InstanceType,
		OsType:           row.OsType,
		Hostname:         row.Hostname,
		ShellPrompt:      row.ShellPrompt,
		SessionUser:      row.SessionUser,
		RequiredFeatures: row.RequiredFeatures,
		BuildFeatures:    row.BuildFeatures,
		SetupScript:      row.SetupScript,
		MachineApps:      row.MachineApps,
		MachineDisplay:   row.MachineDisplay,
		MachineBoot:      row.MachineBoot,
	}
	if err := tx.Create(&template).Error; err != nil {
		return err
	}
	return tx.Table("scenarios").Where("id = ?", row.ID).Update("machine_template_id", template.ID).Error
}
