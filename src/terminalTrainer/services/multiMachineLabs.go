package services

import (
	configRepositories "soli/formations/src/configuration/repositories"
	"soli/formations/src/terminalTrainer/models"

	"gorm.io/gorm"
)

// MultiMachineLabsFeatureKey is the platform switch for labs of more than one
// machine, with switches and cables between them.
const MultiMachineLabsFeatureKey = "multi_machine_labs"

// MultiMachineLabsEnabled reads the platform switch, failing closed like
// LocalMachinesEnabled. A lab's machines are machine templates, so it needs
// the machine_templates switch on too.
func MultiMachineLabsEnabled(db *gorm.DB) bool {
	if !MachineTemplatesEnabled(db) {
		return false
	}
	feature, err := configRepositories.NewFeatureRepository(db).GetFeatureByKey(MultiMachineLabsFeatureKey)
	return err == nil && feature.Enabled
}

// LabMachinesCeiling is the most machines tt-backend runs in one lab (its
// switches: models.LabSwitchesCeiling, a network rule).
const LabMachinesCeiling = models.MaxLabMachines

// MayHaveLabMachines says whether a lab may have count machines. Adding a
// machine asks it with the count after the addition; launching a lab asks it
// with the lab's count. No plan caps the count: a lab launches when its
// machines' summed size fits the learner's budget (QuotaService), the one
// rule a launch applies.
func MayHaveLabMachines(db *gorm.DB, count int) bool {
	return count <= LabMachinesCap(db)
}

// LabMachinesCap is the one answer to "how many machines may a lab have":
// one with the platform switch off (every lab has its main machine),
// otherwise LabMachinesCeiling. Authoring and launch share it; the authoring
// right (CanAuthorMachineTemplates) is checked by the authoring paths.
func LabMachinesCap(db *gorm.DB) int {
	if !MultiMachineLabsEnabled(db) {
		return 1
	}
	return LabMachinesCeiling
}
