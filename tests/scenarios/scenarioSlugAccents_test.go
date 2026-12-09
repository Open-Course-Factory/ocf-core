package scenarios_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	"soli/formations/src/scenarios/utils"
)

func TestGenerateSlug_KeepsTheLetterUnderAnAccent(t *testing.T) {
	assert.Equal(t, "defi-1-le-disque-est-plein", utils.GenerateSlug("Défi #1 - Le disque est plein"))
	assert.Equal(t, "reseau-securise-a-la-cle", utils.GenerateSlug("Réseau sécurisé à la clé"))
	assert.Equal(t, "", utils.GenerateSlug(""))
}

// A lab stored under the slug an accent used to lose ("dfi-…") is still the
// one a new import of the same title replaces: no duplicate.
func TestSeedScenario_ReplacesALabStoredUnderTheOldSlug(t *testing.T) {
	db := freshTestDB(t)
	org := uuid.New()
	input := fullyPopulatedScenarioInput()
	input.Title = "Défi #1 - Le disque est plein"
	seeder := services.NewScenarioSeedService(db)
	first, _, err := seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.Scenario{}).Where("id = ?", first.ID).Update("name", "dfi-1-le-disque-est-plein").Error)

	again, isUpdate, err := seeder.SeedScenario(input, "author", nil, &org)
	require.NoError(t, err)
	assert.True(t, isUpdate)
	assert.Equal(t, first.ID, again.ID)
}
