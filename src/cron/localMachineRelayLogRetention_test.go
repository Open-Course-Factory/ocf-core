package cron

import (
	"testing"
	"time"

	configModels "soli/formations/src/configuration/models"
	"soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func relayLogTestDB(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.LocalMachineRelayConnection{}, &configModels.Feature{}))
	return db
}

func connectionStarted(daysAgo int) *models.LocalMachineRelayConnection {
	return &models.LocalMachineRelayConnection{RelayID: uuid.New(), TerminalID: "local-x",
		StartedAt: time.Now().Add(-time.Duration(daysAgo) * 24 * time.Hour)}
}

func connectionsLeft(t *testing.T, db *gorm.DB) int64 {
	var n int64
	require.NoError(t, db.Unscoped().Model(&models.LocalMachineRelayConnection{}).Count(&n).Error)
	return n
}

func TestLocalMachineRelayLogRetention_KeepsAYearByDefault(t *testing.T) {
	db := relayLogTestDB(t)
	require.NoError(t, db.Create(connectionStarted(366)).Error)
	require.NoError(t, db.Create(connectionStarted(364)).Error)

	StartLocalMachineRelayLogRetentionJob(db)
	require.EqualValues(t, 1, connectionsLeft(t, db), "the 366-day-old record goes, the 364-day-old one stays")
}

func TestLocalMachineRelayLogRetention_UsesThePlatformSetting(t *testing.T) {
	db := relayLogTestDB(t)
	require.NoError(t, db.Create(&configModels.Feature{Key: terminalServices.LocalMachineRelayLogRetentionDaysKey, Name: "r", Enabled: true, Value: "30"}).Error)
	require.NoError(t, db.Create(connectionStarted(31)).Error)
	require.NoError(t, db.Create(connectionStarted(29)).Error)

	StartLocalMachineRelayLogRetentionJob(db)
	require.EqualValues(t, 1, connectionsLeft(t, db))
}
