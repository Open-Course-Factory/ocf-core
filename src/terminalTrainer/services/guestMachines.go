package services

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"soli/formations/src/auth/casdoor"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"

	"gorm.io/gorm"
)

// ErrGuestMachinesFull refuses a guest a run while the platform's cap of live
// guest runs is reached.
var ErrGuestMachinesFull = errors.New("every machine for visitors is in use")

// CountLiveGuestRuns is how many guest runs have a machine running right now,
// a lab run counting once whatever its machines: the one count the start cap
// and the public availability both read.
func CountLiveGuestRuns(db *gorm.DB) (int, error) {
	var live int64
	err := db.Model(&models.Terminal{}).Scopes(models.RunningDisplayScope).
		Where("terminals.user_id LIKE ?", casdoor.GuestUserIDPrefix+"%").
		// Written out: gorm counts rows when Distinct takes an expression.
		Select("COUNT(DISTINCT COALESCE(NULLIF(terminals.lab_run_id, ''), terminals.session_id))").Scan(&live).Error
	return int(live), err
}

// StartGuestLocalSession starts the machine of a guest's run in their browser,
// for ttl, unless capacity guest runs are already live. A guest has no
// tt-backend key and none is asked for: the terminal row needs a key row to
// belong to, and nothing reads its API key, since a machine in the browser
// never asks tt-backend for anything.
func StartGuestLocalSession(db *gorm.DB, guestID string, input dto.CreateComposedSessionInput, ttl time.Duration, capacity int) (*models.Terminal, error) {
	return startGuestMachines(db, guestID, "", []dto.LabRunMachine{{Session: input}}, ttl, capacity)
}

// StartGuestLocalLabRun starts every machine of a guest's lab run in their
// browser, linked as one lab run as StartLocalLabRun links a learner's: the
// run takes one place under the cap, and starts whole or not at all. It answers
// the main machine, the first of run.
func StartGuestLocalLabRun(db *gorm.DB, guestID string, run dto.LabRunInput, ttl time.Duration, capacity int) (*models.Terminal, error) {
	return startGuestMachines(db, guestID, uuid.NewString(), run.Machines, ttl, capacity)
}

// startGuestMachines stores the rows of machines, linked as lab run labRunID
// when it is not "", unless capacity guest runs are already live: the count and
// the inserts share one transaction under the cap's lock.
func startGuestMachines(db *gorm.DB, guestID, labRunID string, machines []dto.LabRunMachine, ttl time.Duration, capacity int) (*models.Terminal, error) {
	if len(machines) == 0 {
		return nil, fmt.Errorf("a guest run needs at least one machine")
	}
	sessions := make([]*models.Terminal, 0, len(machines))
	for _, machine := range machines {
		session, err := guestSessionRow(guestID, machine.Session, ttl)
		if err != nil {
			return nil, err
		}
		if labRunID != "" {
			session.LabRunID, session.LabMachine = labRunID, machine.Name
			session.LabPorts = pluggedLabPorts(machine.NICs)
		}
		sessions = append(sessions, session)
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		// Serialises concurrent starts on PostgreSQL so the cap holds; SQLite
		// serialises writers itself.
		if tx.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "guest_machines").Error; err != nil {
				return fmt.Errorf("lock guest runs: %w", err)
			}
		}
		live, err := CountLiveGuestRuns(tx)
		if err != nil {
			return fmt.Errorf("count guest runs: %w", err)
		}
		if live >= capacity {
			return ErrGuestMachinesFull
		}
		key := models.UserTerminalKey{UserID: guestID, KeyName: "guest", IsActive: true}
		if err := tx.Create(&key).Error; err != nil {
			return fmt.Errorf("create guest key row: %w", err)
		}
		for _, session := range sessions {
			session.UserTerminalKeyID = key.ID
		}
		return tx.Create(sessions).Error
	})
	if err != nil {
		return nil, err
	}
	return sessions[0], nil
}

// guestSessionRow is the row of one guest machine in the browser, running for
// ttl, before it is stored: no feature, no package, nothing kept.
func guestSessionRow(guestID string, input dto.CreateComposedSessionInput, ttl time.Duration) (*models.Terminal, error) {
	input.Backend = models.LocalBackend
	input.PersistenceMode = PersistenceModeEphemeral
	input.Features, input.BuildFeatures, input.Packages = nil, nil, nil
	input.Expiry = int(ttl.Seconds())
	created, err := browserHost{}.createSession(input.Backend, map[string]any{"expiry": input.Expiry}, "")
	if err != nil {
		return nil, err
	}
	session := newTerminalRow(guestID, nil, &models.UserTerminalKey{}, input)
	session.SessionID = created.SessionID
	session.State = models.StateRunning
	session.ExpiresAt = time.Unix(created.ExpiresAt, 0)
	session.Backend = created.Backend
	session.TemplateBuild = input.TemplateBuild // offered to the page, as localSessionRow's
	return session, nil
}
