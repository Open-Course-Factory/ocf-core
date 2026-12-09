package initialization

import (
	"fmt"
	"log"

	scenarioModels "soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// legacyScenarioTemplateColumn is scenarios.machine_template_id, which the code
// before lab machines read a lab's template from. The Scenario model no longer
// declares it; the migrations below still read it, and it stays, unread
// otherwise, as the rollback path.
type legacyScenarioTemplateColumn struct {
	MachineTemplateID *uuid.UUID `gorm:"type:uuid;index"`
}

func (legacyScenarioTemplateColumn) TableName() string { return "scenarios" }

// KeepLegacyScenarioTemplateColumn makes sure scenarios.machine_template_id
// exists, as the code before lab machines created it: a database upgraded
// from before machine templates gets it for MigrateScenarioMachineTemplates to
// fill.
func KeepLegacyScenarioTemplateColumn(db *gorm.DB) error {
	return db.AutoMigrate(&legacyScenarioTemplateColumn{})
}

// labWithoutMainMachine is a lab the code before lab machines pointed at its
// template, with that template's hostname.
type labWithoutMainMachine struct {
	ID                uuid.UUID
	MachineTemplateID uuid.UUID
	Hostname          string
}

// MigrateLabMainMachines gives every lab that names a machine template in the
// legacy column, and has no main machine yet, its main machine on that
// template, named after the template's hostname (MainMachineName). Archived
// and soft-deleted labs too, so that a restore finds their machine.
// Idempotent: a lab with a main machine is never touched again. An error
// leaves labs without their machine, so the caller stops startup on it.
func MigrateLabMainMachines(db *gorm.DB) error {
	if err := giveLabsTheirMainMachine(db); err != nil {
		return err
	}
	logLabsLeftWithoutMainMachine(db)
	return nil
}

// labsWithoutMainMachine are the scenarios rows, deleted ones included, with
// no main machine.
func labsWithoutMainMachine(db *gorm.DB) *gorm.DB {
	return db.Table("scenarios").
		Where(`NOT EXISTS (SELECT 1 FROM scenario_machines WHERE scenario_machines.scenario_id = scenarios.id AND scenario_machines."order" = ?)`,
			scenarioModels.MainMachineOrder)
}

// logLabsLeftWithoutMainMachine reports the labs the move could not give a
// machine (their legacy template is missing): they no longer run.
func logLabsLeftWithoutMainMachine(db *gorm.DB) {
	var left int64
	if err := labsWithoutMainMachine(db).Count(&left).Error; err != nil {
		log.Printf("[LAB-MACHINE-MIGRATION] could not count the labs left without a main machine: %v", err)
		return
	}
	if left > 0 {
		log.Printf("[LAB-MACHINE-MIGRATION] %d labs are left without a main machine: their machine template is missing", left)
	}
}

// giveLabsTheirMainMachine creates the main machines MigrateLabMainMachines
// describes.
func giveLabsTheirMainMachine(db *gorm.DB) error {
	var labs []labWithoutMainMachine
	err := labsWithoutMainMachine(db).
		Select("scenarios.id, scenarios.machine_template_id, machine_templates.hostname").
		Joins("JOIN machine_templates ON machine_templates.id = scenarios.machine_template_id").
		Scan(&labs).Error
	if err != nil {
		return fmt.Errorf("read the labs without a main machine: %w", err)
	}
	if len(labs) == 0 {
		return nil
	}
	machines := make([]scenarioModels.ScenarioMachine, 0, len(labs))
	for _, lab := range labs {
		machines = append(machines, scenarioModels.ScenarioMachine{
			ScenarioID:        lab.ID,
			Name:              scenarioModels.MainMachineName(lab.Hostname),
			MachineTemplateID: lab.MachineTemplateID,
			Order:             scenarioModels.MainMachineOrder,
		})
	}
	if err := db.CreateInBatches(&machines, 200).Error; err != nil {
		return fmt.Errorf("give labs their main machine: %w", err)
	}
	log.Printf("[LAB-MACHINE-MIGRATION] %d labs got their main machine", len(machines))
	return nil
}
