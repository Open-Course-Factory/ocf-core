package scenarios_test

// allow_rewiring travels in the lab file, both formats; a lab that does not
// allow it exports as before, without the key.

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

func rewiringLabInput(allow *bool) dto.SeedScenarioInput {
	return dto.SeedScenarioInput{Title: "Rewiring lab " + uuid.NewString()[:6], InstanceType: "s", AllowRewiring: allow,
		Steps: []dto.SeedStepInput{{Title: "Cut it"}}}
}

func TestAllowRewiring_JSONRoundTrip(t *testing.T) {
	db := freshTestDB(t)
	yes := true
	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(rewiringLabInput(&yes), "author", nil, nil)
	require.NoError(t, err)
	assert.True(t, lab.AllowRewiring)

	exported, err := services.NewScenarioExportService(db).ExportAsJSON(lab.ID)
	require.NoError(t, err)
	require.NotNil(t, exported.AllowRewiring)
	assert.True(t, *exported.AllowRewiring)

	plain, _, err := services.NewScenarioSeedService(db).SeedScenario(rewiringLabInput(nil), "author", nil, nil)
	require.NoError(t, err)
	assert.False(t, plain.AllowRewiring)
	plainExport, err := services.NewScenarioExportService(db).ExportAsJSON(plain.ID)
	require.NoError(t, err)
	raw, err := json.Marshal(plainExport)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "allow_rewiring", "a lab that does not allow it exports as before")
}

func TestAllowRewiring_ReimportWithoutTheKeyKeepsIt(t *testing.T) {
	db := freshTestDB(t)
	yes := true
	input := rewiringLabInput(&yes)
	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(input, "author", nil, nil)
	require.NoError(t, err)

	input.AllowRewiring = nil
	_, _, err = services.NewScenarioSeedService(db).SeedScenario(input, "author", nil, nil)
	require.NoError(t, err)

	var reloaded models.Scenario
	require.NoError(t, db.First(&reloaded, "id = ?", lab.ID).Error)
	assert.True(t, reloaded.AllowRewiring)
}

func TestAllowRewiring_ArchiveRoundTrip(t *testing.T) {
	db := freshTestDB(t)
	yes := true
	lab, _, err := services.NewScenarioSeedService(db).SeedScenario(rewiringLabInput(&yes), "author", nil, nil)
	require.NoError(t, err)

	zipBytes, _, err := services.NewScenarioExportService(db).ExportAsArchive(lab.ID)
	require.NoError(t, err)
	org := uuid.New()
	imported, err := services.NewScenarioImporterService(db).ImportFromDirectory(extractArchiveForTest(t, zipBytes), "author", nil, &org, "upload")
	require.NoError(t, err)

	assert.True(t, imported.AllowRewiring)
}
