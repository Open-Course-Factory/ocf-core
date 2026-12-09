package authorization_tests

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioModels "soli/formations/src/scenarios/models"
)

// A lab with a switch is a lab run (services.IsLabRun), which a browser cannot
// hold: a "by account" one goes to containers for a learner, and a guest, who
// has no container, is refused, as for a lab of several machines.
func TestStartChallenge_ByAccountLabWithASwitch_NotInTheBrowser(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	labID := seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineByAccount, time.Now().Add(-time.Hour))
	require.NoError(t, stack.db.Create(&scenarioModels.ScenarioSwitch{ScenarioID: labID, Name: "lan", Kind: scenarioModels.SwitchKindLab}).Error)

	assert.Equal(t, http.StatusConflict, startChallenge(t, stack, 1, "198.51.100.40").Code)
}
