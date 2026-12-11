package services

import (
	"errors"
	"fmt"
	"time"

	"soli/formations/src/auth/casdoor"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"

	"gorm.io/gorm"
)

// ErrGuestMachinesFull refuses a guest a machine while the platform's cap of
// live guest machines is reached.
var ErrGuestMachinesFull = errors.New("every machine for visitors is in use")

// liveGuestMachines are the guests' machines running right now: the one count
// the start cap and the public availability both read.
func liveGuestMachines(tx *gorm.DB) *gorm.DB {
	return tx.Model(&models.Terminal{}).Scopes(models.RunningDisplayScope).
		Where("terminals.user_id LIKE ?", casdoor.GuestUserIDPrefix+"%")
}

// CountLiveGuestMachines is how many guest machines are running.
func CountLiveGuestMachines(db *gorm.DB) (int, error) {
	var live int64
	err := liveGuestMachines(db).Count(&live).Error
	return int(live), err
}

// StartGuestLocalSession starts the machine of a guest's run in their browser,
// for ttl, unless capacity guest machines already run. A guest has no
// tt-backend key and none is asked for: the terminal row needs a key row to
// belong to, and nothing reads its API key, since a machine in the browser
// never asks tt-backend for anything.
func StartGuestLocalSession(db *gorm.DB, guestID string, input dto.CreateComposedSessionInput, ttl time.Duration, capacity int) (*models.Terminal, error) {
	input.Backend = models.LocalBackend
	input.PersistenceMode = PersistenceModeEphemeral
	input.Features, input.BuildFeatures, input.Packages = nil, nil, nil
	input.Expiry = int(ttl.Seconds())
	created, err := browserHost{}.createSession(input.Backend, map[string]any{"expiry": input.Expiry}, "")
	if err != nil {
		return nil, err
	}

	var session *models.Terminal
	err = db.Transaction(func(tx *gorm.DB) error {
		// Serialises concurrent starts on PostgreSQL so the cap holds; SQLite
		// serialises writers itself.
		if tx.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "guest_machines").Error; err != nil {
				return fmt.Errorf("lock guest machines: %w", err)
			}
		}
		var live int64
		if err := liveGuestMachines(tx).Count(&live).Error; err != nil {
			return fmt.Errorf("count guest machines: %w", err)
		}
		if int(live) >= capacity {
			return ErrGuestMachinesFull
		}
		key := models.UserTerminalKey{UserID: guestID, KeyName: "guest", IsActive: true}
		if err := tx.Create(&key).Error; err != nil {
			return fmt.Errorf("create guest key row: %w", err)
		}
		session = newTerminalRow(guestID, nil, &key, input)
		session.SessionID = created.SessionID
		session.State = models.StateRunning
		session.ExpiresAt = time.Unix(created.ExpiresAt, 0)
		session.Backend = created.Backend
		session.TemplateBuild = input.TemplateBuild // offered to the page, as localSessionRow's
		return tx.Create(session).Error
	})
	if err != nil {
		return nil, err
	}
	return session, nil
}
