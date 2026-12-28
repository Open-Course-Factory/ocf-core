package services

import (
	"soli/formations/src/payment/models"
)

// DerivePlanEntitlements projects a plan's TYPED capability fields into the
// canonical entitlement-string set consumed by the feature endpoints. It is the
// single source of truth replacing the legacy free-form plan.Features array on
// the entitlement-resolution paths.
//
// Emitted entitlement registry (the ONLY strings this projection produces):
//   - "group_management" + "multiple_groups"  ← GroupManagementEnabled
//   - "network_access"                        ← NetworkAccessEnabled
//   - "data_persistence"                      ← DataPersistenceEnabled
//   - "command_history"                       ← CommandHistoryRetentionDays > 0
//   - "session_supervision"                   ← SessionSupervisionEnabled
//   - "machine_templates"                     ← MachineTemplatesEnabled
//   - "lab_authoring"                         ← LabAuthoringEnabled
//   - "learning_paths"                        ← LearningPathsEnabled
//
// Deliberately NOT emitted: api_access, advanced_terminals. A nil plan or a
// zero-valued plan yields an empty slice.
func DerivePlanEntitlements(plan *models.SubscriptionPlan) []string {
	entitlements := []string{}
	if plan == nil {
		return entitlements
	}
	if plan.GroupManagementEnabled {
		entitlements = append(entitlements, "group_management", "multiple_groups")
	}
	if plan.NetworkAccessEnabled {
		entitlements = append(entitlements, "network_access")
	}
	if plan.DataPersistenceEnabled {
		entitlements = append(entitlements, "data_persistence")
	}
	if plan.CommandHistoryRetentionDays > 0 {
		entitlements = append(entitlements, "command_history")
	}
	if plan.SessionSupervisionEnabled {
		entitlements = append(entitlements, "session_supervision")
	}
	// A hint for menus ("available in organization X"); the right to author
	// templates is CanAuthorMachineTemplates.
	if plan.MachineTemplatesEnabled {
		entitlements = append(entitlements, "machine_templates")
	}
	// The same kind of hint; the right to write labs is CanAuthorLabs.
	if plan.LabAuthoringEnabled {
		entitlements = append(entitlements, "lab_authoring")
	}
	// The same kind of hint; the right to follow paths is CanFollowLearningPaths.
	if plan.LearningPathsEnabled {
		entitlements = append(entitlements, "learning_paths")
	}
	return entitlements
}
