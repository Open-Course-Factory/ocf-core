package services

import (
	"testing"
	"time"

	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// A wait for the tab of a terminal ended elsewhere (an abandon, a trainer's
// stop, a lost machine) is released by the next sweep; a live terminal's is kept.
func TestSweepLocalMachines_ReleasesWaitsForTerminalsNoLongerLive(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&terminalModels.Terminal{}))
	live := terminalModels.LocalSessionIDPrefix + "live"
	require.NoError(t, db.Create(&terminalModels.Terminal{SessionID: live, UserID: "u", State: terminalModels.StateRunning,
		ExpiresAt: time.Now().Add(time.Hour)}).Error)
	ended := terminalModels.LocalSessionIDPrefix + "ended"

	hub := NewLocalAgents(db, LocalAgentsConfig{})
	waitingLive, waitingEnded := make(chan struct{}), make(chan struct{})
	hub.arrivals[live], hub.arrivals[ended] = waitingLive, waitingEnded

	SweepLocalMachines(db, hub, time.Hour, func(string) error { return nil })

	assert.NotContains(t, hub.arrivals, ended)
	assert.Contains(t, hub.arrivals, live)
	select {
	case <-waitingEnded:
	default:
		t.Fatal("a wait for the ended terminal's tab is not released")
	}
}
