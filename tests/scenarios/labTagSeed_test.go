package scenarios_test

// The platform starts with six lab tags. Startup creates the ones it never
// created, and leaves the administrators' edits and deletions alone.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/initialization"
	"soli/formations/src/scenarios/models"
)

func TestSeedLabTags_FreshDatabase_GetsTheSixInOrder(t *testing.T) {
	db := freshTestDB(t)

	require.NoError(t, initialization.SeedLabTags(db))
	require.NoError(t, initialization.SeedLabTags(db))

	var tags []models.LabTag
	require.NoError(t, db.Order("position").Find(&tags).Error)
	type tag struct{ key, fr, en, color string }
	got := make([]tag, 0, len(tags))
	for _, t := range tags {
		got = append(got, tag{t.Key, t.NameFr, t.NameEn, t.Color})
	}
	assert.Equal(t, []tag{
		{"linux", "Linux et shell", "Linux and shell", models.LabTagColorGreen},
		{"sysadmin", "Administration système", "System administration", models.LabTagColorBlue},
		{"network", "Réseau", "Networking", models.LabTagColorViolet},
		{"containers", "Conteneurs", "Containers", models.LabTagColorTeal},
		{"programming", "Programmation", "Programming", models.LabTagColorYellow},
		{"security", "Sécurité", "Security", models.LabTagColorRose},
	}, got)
}

// An administrator renamed one tag and deleted another: the next start
// recreates neither.
func TestSeedLabTags_AdministratorsEditsAndDeletions_Kept(t *testing.T) {
	db := freshTestDB(t)
	require.NoError(t, initialization.SeedLabTags(db))
	require.NoError(t, db.Model(&models.LabTag{}).Where("key = ?", "network").Update("name_fr", "Réseaux").Error)
	require.NoError(t, db.Where("key = ?", "security").Delete(&models.LabTag{}).Error)

	require.NoError(t, initialization.SeedLabTags(db))

	var keys []string
	require.NoError(t, db.Model(&models.LabTag{}).Order("position").Pluck("key", &keys).Error)
	assert.Equal(t, []string{"linux", "sysadmin", "network", "containers", "programming"}, keys)
	var network models.LabTag
	require.NoError(t, db.First(&network, "key = ?", "network").Error)
	assert.Equal(t, "Réseaux", network.NameFr)
}
