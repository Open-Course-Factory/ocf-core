package authorization_tests

// Measurement of the public challenges: anonymous counts in challenge_events,
// written by the public events route (what only the browser sees) and by the
// server (start, full, ready, finish), read back by administrators.

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	scenarioModels "soli/formations/src/scenarios/models"
)

func postChallengeEvent(t *testing.T, stack *matrixStack, number int, body string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/public/challenges/"+strconv.Itoa(number)+"/events", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = net.JoinHostPort("198.51.100.40", "4000")
	rec := httptest.NewRecorder()
	stack.router.ServeHTTP(rec, req)
	return rec.Code
}

func challengeEvents(t *testing.T, db *gorm.DB) []scenarioModels.ChallengeEvent {
	t.Helper()
	var events []scenarioModels.ChallengeEvent
	require.NoError(t, db.Order("id").Find(&events).Error)
	return events
}

func TestChallengeEvents_PublicRoute_RecordsBrowserEventsOnly(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	seedChallenge(t, stack.db, 2, scenarioModels.ScenarioMachineLocal, time.Now().Add(time.Hour))

	accepted := []string{
		`{"event":"view","detail":"linkedin","device":"desktop"}`,
		`{"event":"refused","detail":"memory","device":"phone"}`,
		`{"event":"share","detail":"copy","device":"tablet"}`,
		`{"event":"trainer_cta","detail":"","device":"unknown"}`,
	}
	for _, body := range accepted {
		assert.Equal(t, http.StatusNoContent, postChallengeEvent(t, stack, 1, body), body)
	}
	rejected := []string{
		`{"event":"start","detail":"","device":"desktop"}`,
		`{"event":"full","detail":"","device":"desktop"}`,
		`{"event":"ready","detail":"","device":"desktop"}`,
		`{"event":"finish","detail":"","device":"desktop"}`,
		`{"event":"click","detail":"","device":"desktop"}`,
		`{"event":"view","detail":"myspace","device":"desktop"}`,
		`{"event":"view","detail":"linkedin","device":"watch"}`,
		`{"event":"trainer_cta","detail":"linkedin","device":"desktop"}`,
		`not json`,
	}
	for _, body := range rejected {
		assert.Equal(t, http.StatusBadRequest, postChallengeEvent(t, stack, 1, body), body)
	}
	assert.Equal(t, http.StatusNotFound, postChallengeEvent(t, stack, 2, accepted[0]), "unpublished")
	assert.Equal(t, http.StatusNotFound, postChallengeEvent(t, stack, 99, accepted[0]), "unknown")

	events := challengeEvents(t, stack.db)
	require.Len(t, events, 4)
	assert.Equal(t, scenarioModels.ChallengeEvent{ID: events[0].ID, ChallengeNumber: 1, Event: "view", Detail: "linkedin", Device: "desktop", CreatedAt: events[0].CreatedAt}, events[0])
	assert.WithinDuration(t, time.Now(), events[0].CreatedAt, time.Minute)
	assert.Equal(t, "trainer_cta", events[3].Event)
}
