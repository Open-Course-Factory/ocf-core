package authorization_tests

// A platform administrator opens and plays a challenge before it is out; for
// anyone else it does not exist yet, and a preview never counts.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	scenarioModels "soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"
)

func publicRequest(t *testing.T, stack *matrixStack, method, path, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "203.0.113.50:4000"
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	stack.router.ServeHTTP(rec, req)
	return rec
}

func TestPublicChallenge_Unpublished_OnlyAnAdministratorReadsIt_NeverCached(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 7, scenarioModels.ScenarioMachineLocal, time.Now().Add(48*time.Hour))
	path := "/api/v1/public/challenges/7"

	for _, bearer := range []string{"", mxLearner, "not-a-known-user"} {
		assert.Equal(t, http.StatusNotFound, publicRequest(t, stack, http.MethodGet, path, bearer).Code, "caller %q", bearer)
	}
	rec := publicRequest(t, stack, http.MethodGet, path, mxAdmin)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"title_fr":"Le serveur"`)
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"), "a shared cache must not hand the preview to visitors")
}

// startedPreview starts challenge number as mxAdmin, and returns the run.
func startedPreview(t *testing.T, stack *matrixStack, number int) (scenarioModels.ScenarioSession, string) {
	t.Helper()
	rec := publicRequest(t, stack, http.MethodPost, "/api/v1/public/challenges/"+strconv.Itoa(number)+"/start", mxAdmin)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var started struct {
		SessionID string `json:"session_id"`
		Token     string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &started))
	var run scenarioModels.ScenarioSession
	require.NoError(t, stack.db.First(&run, "id = ?", started.SessionID).Error)
	return run, started.Token
}

func TestStartChallenge_Unpublished_AnAdministratorPlaysAPreviewThatCountsNothing(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	seedChallenge(t, stack.db, 8, scenarioModels.ScenarioMachineLocal, time.Now().Add(48*time.Hour))

	assert.Equal(t, http.StatusNotFound, publicRequest(t, stack, http.MethodPost, "/api/v1/public/challenges/8/start", mxLearner).Code)

	run, _ := startedPreview(t, stack, 8)
	assert.True(t, run.IsPreview)
	assert.Nil(t, run.ChallengeNumber, "its ready and finish are not counted")
	var events int64
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeEvent{}).Count(&events).Error)
	assert.Zero(t, events, "its start is not counted")
}

// A finished preview has its time on screen, but no signed result to share
// and no time a mailing-list address could keep.
func TestChallengePreview_Finished_NoShareableResult_NoKeptTime(t *testing.T) {
	stack := subscriberStack(t)
	openGuestChallenges(t, stack.db, true, roomySettings)
	seedChallenge(t, stack.db, 9, scenarioModels.ScenarioMachineLocal, time.Now().Add(48*time.Hour))
	run, token := startedPreview(t, stack, 9)

	out := completeRun(t, stack, seededGuestRun{id: run.ID, guestID: run.UserID, token: token}, 0)
	assert.Equal(t, true, out["plausible"], "a visitor's run like this one would be shareable")
	assert.NotContains(t, out, "result_share")

	mailer := &recordingMailer{}
	err := scenarioServices.NewChallengeSubscriptions(stack.db, mailer).Subscribe("player@example.com", "fr", token)
	assert.ErrorIs(t, err, scenarioServices.ErrInvalidRunToken)
	assert.Empty(t, mailer.sent)
}

func TestStartChallenge_PreviewOnAFullPlatform_RefusalNotCounted(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	openGuestChallenges(t, stack.db, true, `{"cap":0,"per_ip_per_10min":100}`)
	seedChallenge(t, stack.db, 10, scenarioModels.ScenarioMachineLocal, time.Now().Add(48*time.Hour))

	rec := publicRequest(t, stack, http.MethodPost, "/api/v1/public/challenges/10/start", mxAdmin)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	var events int64
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeEvent{}).Count(&events).Error)
	assert.Zero(t, events)
}

// The public list shows what is out, and when the next one opens; an
// administrator's bearer changes nothing there.
func TestPublicChallengeList_PublishedOnly_WithTheNextOpening(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	next := time.Now().Add(48 * time.Hour).Truncate(time.Second).UTC()
	seedChallenge(t, stack.db, 11, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	seedChallenge(t, stack.db, 12, scenarioModels.ScenarioMachineLocal, next)
	seedChallenge(t, stack.db, 13, scenarioModels.ScenarioMachineLocal, next.Add(7*24*time.Hour))

	rec := publicRequest(t, stack, http.MethodGet, "/api/v1/public/challenges", mxAdmin)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list struct {
		Challenges []struct {
			Number int `json:"number"`
		} `json:"challenges"`
		NextPublishAt *time.Time `json:"next_publish_at"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Challenges, 1)
	assert.Equal(t, 11, list.Challenges[0].Number)
	require.NotNil(t, list.NextPublishAt)
	assert.True(t, list.NextPublishAt.Equal(next), "%s", list.NextPublishAt)
}
