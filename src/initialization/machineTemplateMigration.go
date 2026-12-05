package initialization

import (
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
	Name             string
	Title            string
	Description      string
	CreatedByID      string
	OrganizationID   *uuid.UUID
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
// are the rollback path. One transaction, idempotent: a second run finds no
// scenario without a template and no image without one.
func MigrateScenarioMachineTemplates(db *gorm.DB) {
	// A database created after the move has no legacy columns, and every
	// scenario in it got its template at creation.
	if !db.Migrator().HasColumn("scenarios", "instance_type") {
		return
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
		log.Printf("[MACHINE-TEMPLATE-MIGRATION] Failed to give scenarios their machine templates: %v", err)
		return
	}
	if migrated > 0 {
		log.Printf("[MACHINE-TEMPLATE-MIGRATION] %d scenarios got a machine template", migrated)
	}
}

// legacyScenarioMachineColumns lists the columns to read, qualified with the
// table: session_user is a PostgreSQL keyword, and bare it reads the
// connection's user instead of the column. A machine column the database never
// had (it skipped the release that added it) is left out and reads as empty.
func legacyScenarioMachineColumns(tx *gorm.DB) string {
	columns := []string{"scenarios.id", "scenarios.name", "scenarios.title", "scenarios.description",
		"scenarios.created_by_id", "scenarios.organization_id"}
	for _, column := range scenarioModels.MachineTemplateColumns {
		if tx.Migrator().HasColumn("scenarios", column) {
			columns = append(columns, "scenarios."+column)
		}
	}
	return strings.Join(columns, ", ")
}

func giveScenarioItsTemplate(tx *gorm.DB, row legacyScenarioMachine) error {
	template := scenarioModels.MachineTemplate{
		Name:             row.Name,
		Title:            row.Title,
		Description:      row.Description,
		CreatedByID:      row.CreatedByID,
		OrganizationID:   row.OrganizationID,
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
