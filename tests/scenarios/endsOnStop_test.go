package scenarios_test

// Whether stopping a run ends it, as the learner's run list says before they
// press Stop: the resume rule applied to the terminal as the stop leaves it.

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalModels "soli/formations/src/terminalTrainer/models"
)

func TestMySessions_EndsOnStop(t *testing.T) {
	cases := map[string]struct {
		persistent, labRun, crashTraps, preview, noTerminal bool
		want                                                bool
	}{
		"lone ephemeral: rebuilt":               {want: false},
		"persistent: paused":                    {persistent: true, want: false},
		"crash traps: the container is the run": {crashTraps: true, want: true},
		"preview: a throwaway run":              {preview: true, want: true},
		"lab run: rebuilt":                      {labRun: true, persistent: true, want: false},
		"lab run with crash traps":              {labRun: true, persistent: true, crashTraps: true, want: true},
		"no terminal: nothing to stop":          {noTerminal: true, want: false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			db := freshTestDB(t)
			learner := "ends-on-stop-" + uuid.NewString()[:8]
			lab := models.Scenario{Name: "eos-" + uuid.NewString()[:8], Title: "Ends on stop", CreatedByID: "author",
				CrashTraps: c.crashTraps, Machines: models.MainMachineOn(&models.MachineTemplate{InstanceType: "S"})}
			require.NoError(t, db.Create(&lab).Error)
			run := models.ScenarioSession{ScenarioID: lab.ID, UserID: learner, Status: "active", StartedAt: time.Now(), IsPreview: c.preview}
			if !c.noTerminal {
				terminal := terminalModels.Terminal{SessionID: "eos-" + uuid.NewString()[:8], UserID: learner, State: terminalModels.StateRunning,
					ExpiresAt: time.Now().Add(time.Hour), UserTerminalKeyID: uuid.New(), PersistenceMode: "ephemeral"}
				if c.persistent {
					terminal.PersistenceMode = terminalModels.PersistenceModePersistent
				}
				if c.labRun {
					terminal.LabRunID, terminal.LabMachine = "lab-eos", "main"
				}
				require.NoError(t, db.Create(&terminal).Error)
				run.TerminalSessionID = &terminal.SessionID
			}
			require.NoError(t, db.Create(&run).Error)

			mine, err := services.NewScenarioSessionService(db, &mockFlagService{}, &mockVerificationService{}).GetMySessions(learner)

			require.NoError(t, err)
			require.Len(t, mine, 1)
			wire, err := json.Marshal(mine[0])
			require.NoError(t, err)
			assert.Contains(t, string(wire), fmt.Sprintf(`"ends_on_stop":%t`, c.want))
		})
	}
}
