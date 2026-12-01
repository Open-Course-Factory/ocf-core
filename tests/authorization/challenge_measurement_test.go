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

func startChallengeFrom(t *testing.T, stack *matrixStack, number int, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/public/challenges/"+strconv.Itoa(number)+"/start", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = net.JoinHostPort("198.51.100.41", "4000")
	rec := httptest.NewRecorder()
	stack.router.ServeHTTP(rec, req)
	return rec
}

func countedEvents(t *testing.T, db *gorm.DB) []string {
	t.Helper()
	var counted []string
	for _, e := range challengeEvents(t, db) {
		counted = append(counted, strconv.Itoa(e.ChallengeNumber)+" "+e.Event+" "+e.Detail+" "+e.Device)
	}
	return counted
}

func TestChallengeEvents_Start_CountsStartAndFullWithTheDevice(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))

	openGuestChallenges(t, stack.db, true, roomySettings)
	require.Equal(t, http.StatusCreated, startChallengeFrom(t, stack, 1, `{"device":"phone"}`).Code)
	require.Equal(t, http.StatusCreated, startChallengeFrom(t, stack, 1, "").Code)
	require.Equal(t, http.StatusCreated, startChallengeFrom(t, stack, 1, `{"device":"watch"}`).Code)

	openGuestChallenges(t, stack.db, true, `{"cap":3,"per_ip_per_10min":100}`)
	require.Equal(t, http.StatusServiceUnavailable, startChallengeFrom(t, stack, 1, `{"device":"tablet"}`).Code)
	openGuestChallenges(t, stack.db, false, roomySettings)
	require.Equal(t, http.StatusServiceUnavailable, startChallengeFrom(t, stack, 1, `{"device":"desktop"}`).Code)
	require.Equal(t, http.StatusServiceUnavailable, startChallengeFrom(t, stack, 99, `{"device":"desktop"}`).Code)

	assert.Equal(t, []string{
		"1 start  phone", "1 start  unknown", "1 start  unknown", "1 full  tablet", "1 full  desktop",
	}, countedEvents(t, stack.db), "an unknown challenge counts nothing")
}
