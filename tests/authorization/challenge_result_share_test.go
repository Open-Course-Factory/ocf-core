package authorization_tests

// A shared result: the run's info signs its time and hints, and a link
// carrying that signature gets a link preview of the result itself.

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioModels "soli/formations/src/scenarios/models"
)

// resultShareOf is the result_share of run's info, "" when it has none.
func resultShareOf(t *testing.T, stack *matrixStack, run seededGuestRun) string {
	t.Helper()
	code, body := stack.do(t, run.token, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + run.id.String() + "/info"})
	require.Equal(t, http.StatusOK, code, body)
	var out struct {
		ResultShare string `json:"result_share"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	return out.ResultShare
}

func TestChallengeResultShare_SessionInfo_SignsPlausibleTimesOnly(t *testing.T) {
	stack := subscriberStack(t)
	run := completedGuestRun(t, stack.db, 7)

	share := resultShareOf(t, stack, run)
	assert.Regexp(t, `^145\.2\.[A-Za-z0-9_-]{22}$`, share, "seconds with the two hints' penalty, hints, then the signature")

	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("min_step_seconds", 200).Error)
	assert.Empty(t, resultShareOf(t, stack, run), "an implausible time is never signed")

	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("min_step_seconds", 0).Error)
	t.Setenv("CHALLENGE_LINK_KEY", "")
	assert.Empty(t, resultShareOf(t, stack, run), "without the link key nothing is signed")
}
