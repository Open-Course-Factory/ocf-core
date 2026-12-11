package initialization

import (
	"log"

	scenarioModels "soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// DecideWhichLabsNeedTheirDesktop says, for the labs made before needs_desktop
// (NULL there), whether they need their desktop: those that always run in the
// browser with a desktop of their own, which were refused where it could not
// show and still are. For the others a desktop is a preference. Once per lab:
// every lab written since says for itself, so a later start changes none.
// Deleted and archived labs too. Runs once every lab has its machines
// (MigrateLabMainMachines).
func DecideWhichLabsNeedTheirDesktop(db *gorm.DB) error {
	result := db.Exec(`UPDATE scenarios SET needs_desktop = (machine = ? AND EXISTS (
			SELECT 1 FROM scenario_machines
			JOIN machine_templates ON machine_templates.id = scenario_machines.machine_template_id
			WHERE scenario_machines.scenario_id = scenarios.id AND scenario_machines.deleted_at IS NULL
				AND machine_templates.lab_owned = ? AND machine_templates.frozen_at IS NULL
				AND machine_templates.machine_display = ?))
		WHERE needs_desktop IS NULL`,
		scenarioModels.ScenarioMachineLocal, true, scenarioModels.ScenarioMachineDisplayDesktop)
	if result.RowsAffected > 0 {
		log.Printf("[LAB-DESKTOP-MIGRATION] decided for %d labs whether they need their desktop", result.RowsAffected)
	}
	return result.Error
}
