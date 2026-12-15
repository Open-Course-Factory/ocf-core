package scenarios_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// Importing a lab again applies the rewiring, desktop and display settings
// its file declares; a file that leaves them out keeps the current ones.
func TestImportScenario_ReimportUpdatesRewiringDesktopAndDisplay(t *testing.T) {
	db := freshTestDB(t)
	importer := services.NewScenarioImporterService(db)
	settingsOf := func(id any) (bool, bool, string) {
		t.Helper()
		var lab models.Scenario
		require.NoError(t, db.Preload("Machines.MachineTemplate").First(&lab, "id = ?", id).Error)
		template, err := lab.Template()
		require.NoError(t, err)
		return lab.AllowRewiring, lab.NeedsDesktop, template.MachineDisplay
	}

	first, err := importer.ImportFromDirectory(writeHostnameScenarioDir(t,
		`"allow_rewiring": false, "needs_desktop": false, "machine_display": "terminal"`), "reimport-user", nil, nil, "")
	require.NoError(t, err)
	rewiring, desktop, display := settingsOf(first.ID)
	require.Equal(t, []any{false, false, "terminal"}, []any{rewiring, desktop, display})

	again, err := importer.ImportFromDirectory(writeHostnameScenarioDir(t,
		`"allow_rewiring": true, "needs_desktop": true, "machine_display": "desktop"`), "reimport-user", nil, nil, "")
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID, "the same lab, imported again")
	rewiring, desktop, display = settingsOf(first.ID)
	assert.True(t, rewiring)
	assert.True(t, desktop)
	assert.Equal(t, "desktop", display)

	_, err = importer.ImportFromDirectory(writeHostnameScenarioDir(t, `"flags": false`), "reimport-user", nil, nil, "")
	require.NoError(t, err)
	rewiring, desktop, display = settingsOf(first.ID)
	assert.Equal(t, []any{true, true, "desktop"}, []any{rewiring, desktop, display}, "absent keeps")
}
