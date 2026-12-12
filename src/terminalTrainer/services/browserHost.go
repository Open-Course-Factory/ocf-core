package services

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"

	paymentServices "soli/formations/src/payment/services"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// defaultLocalExpiry is how long a local session lasts when its plan sets no
// duration, as tt-backend's default does for a container.
const defaultLocalExpiry = time.Hour

// browserHost is the host of machines that run in the learner's browser tab.
// There is nothing to build or stop on a server: it names the session and
// gives it its expiry, and the tab does the rest. It keeps a lab run's cables
// in db, their only record (Terminal.LabPorts).
type browserHost struct {
	db *gorm.DB
}

func (browserHost) Name() string { return BrowserRuntime }

func (browserHost) Capabilities(bool) Capabilities { return models.BrowserCapabilities() }

func (browserHost) createSession(_ string, body map[string]any, _ string) (*dto.TerminalTrainerSessionResponse, error) {
	expiry := defaultLocalExpiry
	if seconds, ok := body["expiry"].(int); ok && seconds > 0 {
		expiry = time.Duration(seconds) * time.Second
	}
	return &dto.TerminalTrainerSessionResponse{
		SessionID: models.LocalSessionIDPrefix + uuid.NewString(),
		ExpiresAt: time.Now().Add(expiry).Unix(),
		Backend:   models.LocalBackend,
	}, nil
}

// StopRun: a local machine keeps nothing, so stopping it ends it.
func (browserHost) StopRun(RunRef) (*time.Time, error) { return nil, nil }

// ResumeRun: a local machine has no pause, so there is never one to start again.
func (browserHost) ResumeRun(RunRef, int) (int64, error) {
	return 0, fmt.Errorf("%w: a machine in the browser cannot be paused", ErrContainerGone)
}

func (browserHost) DeleteRun(RunRef) error { return nil }

// ExtendExpiry: no server keeps a clock for a machine in the browser. No run
// asks today: a prepared run, the only one whose clock restarts, is never
// local.
func (browserHost) ExtendExpiry(RunRef, int) (int64, error) {
	return 0, fmt.Errorf("a machine in the browser has no clock on a server to restart")
}

// BuildComplete: a machine in the browser was given no build features to take back.
func (browserHost) BuildComplete(RunRef) error { return nil }

// SetPort records the cable's new state on its machine's row, then tells the
// page (SetLabPortObserver), whose switch cuts or restores it.
func (h browserHost) SetPort(run RunRef, machine, port string, connected bool) error {
	err := h.db.Transaction(func(tx *gorm.DB) error {
		var row models.Terminal
		query := tx.Where("lab_run_id = ? AND lab_machine = ?", run.LabRunID, machine)
		// Two changes of one machine's cables must not each write back the
		// ports the other did not see.
		if paymentServices.SupportsRowLock(tx) {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		err := query.First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w: %s", ErrNoSuchLabPort, machine)
		}
		if err != nil {
			return fmt.Errorf("load the machine's ports: %w", err)
		}
		i := slices.IndexFunc(row.LabPorts, func(p models.LabPort) bool { return p.Port == port })
		if i < 0 {
			return fmt.Errorf("%w: %s/%s", ErrNoSuchLabPort, machine, port)
		}
		row.LabPorts[i].Connected = connected
		return tx.Model(&row).Select("lab_ports").Updates(&row).Error
	})
	if err != nil {
		return err
	}
	labPortChanged.notify(run.SessionID, machine, port, connected)
	return nil
}

// SetNetwork: a machine in the browser reaches the internet through core's
// relays only, and the recorded cut is what stops them: no new relay token
// (LocalMachineRelayFor), and the relays close the machine at their next log
// push (EndedLocalMachines).
func (browserHost) SetNetwork(RunRef, bool) error { return nil }

// PortStates reads the run's cables from its machines' rows; the page's
// switch can cut any of them.
func (h browserHost) PortStates(run RunRef) (*dto.LabState, error) {
	var rows []models.Terminal
	if err := h.db.Select("lab_machine", "lab_ports").Where("lab_run_id = ?", run.LabRunID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load the lab run's ports: %w", err)
	}
	rewiring := true
	state := &dto.LabState{RewiringSupported: &rewiring, Ports: []dto.LabPortState{}}
	for _, row := range rows {
		for _, port := range row.LabPorts {
			state.Ports = append(state.Ports, dto.LabPortState{Machine: row.LabMachine, Port: port.Port, Connected: port.Connected})
		}
	}
	return state, nil
}

// ErrNoSuchLabPort is a cable change on a port the run's machine does not have.
var ErrNoSuchLabPort = errors.New("this run's machine has no cable on that port")
