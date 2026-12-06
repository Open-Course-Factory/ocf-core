package scenarios_test

// A deleted lab leaves no class assignment behind: the class's Labs tab would
// show a card with no lab on it.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/entityManagement/hooks"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
)

func TestScenarioDeleteHook_DeletesTheLabsAssignments(t *testing.T) {
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "lab-owner")
	lab := createTestScenarioForOrg(t, db, orgID, "deleted-lab")
	classID := createTestGroupInOrg(t, db, orgID, "lab-owner")
	createScenarioAssignment(t, db, lab.ID, &classID, &orgID, "group")
	require.NoError(t, db.Delete(lab).Error)

	require.NoError(t, scenarioHooks.NewScenarioDeleteCleanupHook(db).Execute(&hooks.HookContext{NewEntity: lab}))

	var left int64
	db.Model(&models.ScenarioAssignment{}).Where("scenario_id = ?", lab.ID).Count(&left)
	assert.Zero(t, left)
}

// Labs deleted before the cleanup existed (2026-11-16) left their assignments:
// the startup migration removes them, and only them.
func TestDropAssignmentsOfDeletedScenarios_RemovesOnlyTheLeftovers(t *testing.T) {
	db := freshTestDB(t)
	orgID := createTestOrg(t, db, "lab-owner")
	classID := createTestGroupInOrg(t, db, orgID, "lab-owner")
	gone := createTestScenarioForOrg(t, db, orgID, "gone-lab")
	kept := createTestScenarioForOrg(t, db, orgID, "kept-lab")
	createScenarioAssignment(t, db, gone.ID, &classID, &orgID, "group")
	createScenarioAssignment(t, db, kept.ID, &classID, &orgID, "group")
	require.NoError(t, db.Delete(gone).Error)

	models.DropAssignmentsOfDeletedScenarios(db)

	var assigned []string
	require.NoError(t, db.Model(&models.ScenarioAssignment{}).Where("group_id = ?", classID).Pluck("scenario_id", &assigned).Error)
	assert.Equal(t, []string{kept.ID.String()}, assigned)
}
