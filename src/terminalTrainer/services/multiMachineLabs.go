package services

import (
	"soli/formations/src/auth/access"
	configRepositories "soli/formations/src/configuration/repositories"
	paymentServices "soli/formations/src/payment/services"

	"github.com/google/uuid"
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
const LabMachinesCeiling = 16

// MayHaveLabMachines says whether this user's lab in this organization may
// have count machines. Adding a machine asks it with the count after the
// addition; launching a lab will ask it with the lab's count on the learner's
// plan.
func MayHaveLabMachines(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID, count int) bool {
	return count <= LabMachinesCap(db, userID, roles, orgID)
}

// LabMachinesCap is the one answer to "how many machines may this user's lab
// in this organization have": one with the platform switch off (every lab has
// its main machine), otherwise the MaxMachinesPerLab of the user's effective
// plan there, from one to LabMachinesCeiling. It is the plan's cap alone,
// shared by authoring and launch; the authoring right
// (CanAuthorMachineTemplates) is checked by the authoring paths. The plan is
// the acting user's in the lab's organization. Platform administrators are
// bound by the switch, not by a plan: they get LabMachinesCeiling.
func LabMachinesCap(db *gorm.DB, userID string, roles []string, orgID *uuid.UUID) int {
	if !MultiMachineLabsEnabled(db) {
		return 1
	}
	if access.IsAdmin(roles) {
		return LabMachinesCeiling
	}
	return min(max(1, planMachinesPerLab(db, userID, orgID)), LabMachinesCeiling)
}

// planMachinesPerLab is the MaxMachinesPerLab of userID's effective plan in
// orgID (their personal plan when nil); one without a plan.
func planMachinesPerLab(db *gorm.DB, userID string, orgID *uuid.UUID) int {
	result, err := paymentServices.NewEffectivePlanService(db).GetUserEffectivePlan(userID, orgID)
	if err != nil || result == nil || result.Plan == nil {
		return 1
	}
	return result.Plan.MaxMachinesPerLab
}
