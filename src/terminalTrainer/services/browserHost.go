package services

import (
	"fmt"
	"time"

	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"

	"github.com/google/uuid"
)

// defaultLocalExpiry is how long a local session lasts when its plan sets no
// duration, as tt-backend's default does for a container.
const defaultLocalExpiry = time.Hour

// browserHost is the host of machines that run in the learner's browser tab.
// There is nothing to build or stop on a server: it names the session and
// gives it its expiry, and the tab does the rest.
type browserHost struct{}

func (browserHost) Name() string { return BrowserRuntime }

// Capabilities: one machine with one port, no switch, kept nowhere; it has
// the internet through the relays, and must fit the learner's device.
func (browserHost) Capabilities(bool) Capabilities {
	return Capabilities{
		MaxMachines:        1,
		MaxPortsPerMachine: 1,
		Internet:           true,
		NeedsDeviceFit:     true,
	}
}

func (browserHost) Console() ConsoleKind { return ConsoleInPage }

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

func (browserHost) SetPort(RunRef, string, string, bool) error { return ErrNotALabRun }

func (browserHost) PortStates(RunRef) (*dto.LabState, error) { return nil, ErrNotALabRun }
