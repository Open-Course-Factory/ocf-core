package scenarios_test

// The template library starts with a default list of categories. Startup
// creates the ones it never created, and leaves the administrators' edits and
// deletions alone.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/initialization"
	"soli/formations/src/scenarios/models"
)

func categoryNamesInOrder(t *testing.T, db *gorm.DB) []string {
	t.Helper()
	var names []string
	require.NoError(t, db.Model(&models.MachineTemplateCategory{}).Order("display_order").Pluck("name", &names).Error)
	return names
}

func TestSeedMachineTemplateCategories_FreshDatabase_GetsTheDefaultsInOrder(t *testing.T) {
	db := freshTestDB(t)

	require.NoError(t, initialization.SeedMachineTemplateCategories(db))
	require.NoError(t, initialization.SeedMachineTemplateCategories(db))

	assert.Equal(t, []string{"Serveurs", "Postes clients", "Réseau", "Stockage et partage", "Web", "Bases de données"},
		categoryNamesInOrder(t, db))
	var englishNames []string
	require.NoError(t, db.Model(&models.MachineTemplateCategory{}).Order("display_order").Pluck("name_en", &englishNames).Error)
	assert.Equal(t, []string{"Servers", "Client workstations", "Networking", "Storage and file sharing", "Web", "Databases"}, englishNames)
	var withoutEnglishDescription int64
	require.NoError(t, db.Model(&models.MachineTemplateCategory{}).Where("description_en IS NULL OR description_en = ''").Count(&withoutEnglishDescription).Error)
	assert.Zero(t, withoutEnglishDescription)
}

// An administrator renamed one default and deleted another: the next start
// recreates neither.
func TestSeedMachineTemplateCategories_AdministratorsEditsAndDeletions_Kept(t *testing.T) {
	db := freshTestDB(t)
	require.NoError(t, initialization.SeedMachineTemplateCategories(db))
	require.NoError(t, db.Model(&models.MachineTemplateCategory{}).Where("name = ?", "Web").Update("name", "Sites web").Error)
	require.NoError(t, db.Where("name = ?", "Bases de données").Delete(&models.MachineTemplateCategory{}).Error)

	require.NoError(t, initialization.SeedMachineTemplateCategories(db))

	assert.Equal(t, []string{"Serveurs", "Postes clients", "Réseau", "Stockage et partage", "Sites web"},
		categoryNamesInOrder(t, db))
}

// A database seeded before the categories had English names gets them; an
// English name an administrator set stays.
func TestSeedMachineTemplateCategories_SeededWithoutEnglish_GetsItsEnglishNames(t *testing.T) {
	db := freshTestDB(t)
	require.NoError(t, initialization.SeedMachineTemplateCategories(db))
	require.NoError(t, db.Model(&models.MachineTemplateCategory{}).Where("1 = 1").
		Updates(map[string]any{"name_en": nil, "description_en": nil}).Error)
	require.NoError(t, db.Model(&models.MachineTemplateCategory{}).Where("name = ?", "Web").Update("name_en", "Websites").Error)

	require.NoError(t, initialization.SeedMachineTemplateCategories(db))

	var englishNames []string
	require.NoError(t, db.Model(&models.MachineTemplateCategory{}).Order("display_order").Pluck("name_en", &englishNames).Error)
	assert.Equal(t, []string{"Servers", "Client workstations", "Networking", "Storage and file sharing", "Websites", "Databases"}, englishNames)
	var network models.MachineTemplateCategory
	require.NoError(t, db.First(&network, "name = ?", "Réseau").Error)
	require.NotNil(t, network.DescriptionEn)
	assert.Equal(t, "Routers, firewalls and network devices", *network.DescriptionEn)
}
