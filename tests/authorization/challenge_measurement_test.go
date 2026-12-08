package authorization_tests

// Measurement of the public challenges: anonymous counts in challenge_events,
// written by the public events route (what only the browser sees) and by the
// server (start, full, ready, finish), read back by administrators.

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/google/uuid"

	scenarioModels "soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"
	terminalServices "soli/formations/src/terminalTrainer/services"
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
	require.NoError(t, db.Order("created_at, id").Find(&events).Error)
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
		`{"event":"share","detail":"email","device":"phone"}`,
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
		`{"event":"view","detail":"linkedin","device":"desktop","pad":"` + strings.Repeat("x", 5000) + `"}`,
	}
	for _, body := range rejected {
		assert.Equal(t, http.StatusBadRequest, postChallengeEvent(t, stack, 1, body), body)
	}
	assert.Equal(t, http.StatusNotFound, postChallengeEvent(t, stack, 2, accepted[0]), "unpublished")
	assert.Equal(t, http.StatusNotFound, postChallengeEvent(t, stack, 99, accepted[0]), "unknown")

	events := challengeEvents(t, stack.db)
	require.Len(t, events, 5)
	assert.Equal(t, []any{1, "view", "linkedin", "desktop"}, []any{events[0].ChallengeNumber, events[0].Event, events[0].Detail, events[0].Device})
	assert.WithinDuration(t, time.Now(), events[0].CreatedAt, time.Minute)
	assert.Equal(t, "trainer_cta", events[4].Event)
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

// finishRun opens the run's console twice and passes its only step.
func finishRun(t *testing.T, stack *matrixStack, actor string, run scenarioModels.ScenarioSession) {
	t.Helper()
	terminalServices.ReportConsoleAttach(*run.TerminalSessionID)
	terminalServices.ReportConsoleAttach(*run.TerminalSessionID)
	code, body := stack.do(t, actor, matrixRequest{method: http.MethodPost, path: "/api/v1/scenario-sessions/" + run.ID.String() + "/verify"})
	require.Equal(t, http.StatusOK, code, body)
	require.NoError(t, stack.db.First(&run, "id = ?", run.ID).Error)
	require.Equal(t, "completed", run.Status)
}

func TestChallengeEvents_ReadyAndFinish_CountedOnceForGuestRunsOnly(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t) // wires the console-attach observer, as main does
	stack.freshWorld(t)
	scenarioID := seedChallenge(t, stack.db, 5, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))

	terminalID := terminalModels.LocalSessionIDPrefix + uuid.NewString()
	require.NoError(t, stack.db.Create(&terminalModels.Terminal{
		SessionID: terminalID, UserID: mxLearner, State: terminalModels.StateRunning,
		ExpiresAt: time.Now().Add(time.Hour), UserTerminalKeyID: uuid.New(),
	}).Error)
	memberRun := scenarioModels.ScenarioSession{ScenarioID: scenarioID, UserID: mxLearner, Status: "active", StartedAt: time.Now(),
		TerminalSessionID: &terminalID, Machine: scenarioModels.ScenarioMachineLocal}
	require.NoError(t, stack.db.Create(&memberRun).Error)
	require.NoError(t, stack.db.Create(&scenarioModels.ScenarioStepProgress{SessionID: memberRun.ID, StepOrder: 0, Status: "active"}).Error)
	finishRun(t, stack, mxLearner, memberRun)
	assert.Empty(t, countedEvents(t, stack.db), "a member's run of the challenge's scenario is not a guest's")

	openGuestChallenges(t, stack.db, true, roomySettings)
	rec := startChallengeFrom(t, stack, 5, `{"device":"tablet"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var started struct {
		SessionID string `json:"session_id"`
		Token     string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &started))
	var guestRun scenarioModels.ScenarioSession
	require.NoError(t, stack.db.First(&guestRun, "id = ?", started.SessionID).Error)
	finishRun(t, stack, started.Token, guestRun)

	assert.Equal(t, []string{"5 start  tablet", "5 ready  tablet", "5 finish  tablet"}, countedEvents(t, stack.db))
}

func TestChallengeStats_AdminReadsCountsPerChallenge_MemberRefused(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-48*time.Hour))
	seedChallenge(t, stack.db, 2, scenarioModels.ScenarioMachineLocal, time.Now().Add(time.Hour))
	for _, e := range []scenarioModels.ChallengeEvent{
		{ChallengeNumber: 1, Event: "view", Detail: "linkedin", Device: "phone"},
		{ChallengeNumber: 1, Event: "view", Detail: "linkedin", Device: "desktop"},
		{ChallengeNumber: 1, Event: "view", Detail: "direct", Device: "desktop"},
		{ChallengeNumber: 1, Event: "refused", Detail: "memory", Device: "phone"},
		{ChallengeNumber: 1, Event: "start", Device: "desktop"},
		{ChallengeNumber: 1, Event: "full", Device: "desktop"},
		{ChallengeNumber: 1, Event: "ready", Device: "desktop"},
		{ChallengeNumber: 1, Event: "finish", Device: "desktop"},
		{ChallengeNumber: 1, Event: "share", Detail: "copy", Device: "desktop"},
		{ChallengeNumber: 1, Event: "trainer_cta", Device: "phone"},
		{ChallengeNumber: 1, Event: "trainer_cta", Device: "desktop"},
	} {
		require.NoError(t, stack.db.Create(&e).Error)
	}

	code, body := stack.do(t, mxLearner, matrixRequest{method: http.MethodGet, path: "/api/v1/challenge-stats"})
	assert.Equal(t, http.StatusForbidden, code, body)

	code, body = stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: "/api/v1/challenge-stats"})
	require.Equal(t, http.StatusOK, code, body)
	var out struct {
		Challenges []map[string]any `json:"challenges"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	require.Len(t, out.Challenges, 2)
	assert.EqualValues(t, 2, out.Challenges[0]["number"], "newest number first")
	assert.Empty(t, out.Challenges[0]["by_device"])

	first, err := json.Marshal(out.Challenges[1])
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"number": 1, "title_fr": "Le serveur", "title_en": "The server", "publish_at": `+string(must(json.Marshal(out.Challenges[1]["publish_at"])))+`,
		"by_device": [
			{"device":"phone","view":1,"refused":1,"start":0,"full":0,"ready":0,"finish":0},
			{"device":"desktop","view":2,"refused":0,"start":1,"full":1,"ready":1,"finish":1}],
		"views_by_source": [{"source":"linkedin","count":2},{"source":"direct","count":1}],
		"refusals": [{"reason":"memory","count":1}],
		"shares": [{"channel":"copy","count":1}],
		"trainer_cta": 2,
		"by_level": []}`, string(first))
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func TestChallengeEvents_Table_HoldsNothingPersonal(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	require.Equal(t, http.StatusNoContent, postChallengeEvent(t, stack, 1, `{"event":"view","detail":"direct","device":"phone"}`))

	columns, err := stack.db.Migrator().ColumnTypes(&scenarioModels.ChallengeEvent{})
	require.NoError(t, err)
	var names []string
	for _, column := range columns {
		names = append(names, column.Name())
	}
	assert.ElementsMatch(t, []string{"id", "created_at", "updated_at", "deleted_at", "owner_ids", "challenge_number", "event", "detail", "device", "level"}, names,
		"no address, run, session, user or user agent: the counts outlive the guest runs")
	events := challengeEvents(t, stack.db)
	require.Len(t, events, 1)
	assert.Empty(t, events[0].OwnerIDs, "an anonymous count has no owner")
}

func TestChallengeEventEntity_AdminReads_MemberRefused_NoGenericWrites(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	require.Equal(t, http.StatusNoContent, postChallengeEvent(t, stack, 1, `{"event":"share","detail":"x","device":"tablet"}`))
	id := challengeEvents(t, stack.db)[0].ID.String()

	for _, path := range []string{"/api/v1/challenge-events", "/api/v1/challenge-events/" + id} {
		code, body := stack.do(t, mxLearner, matrixRequest{method: http.MethodGet, path: path})
		assert.Equal(t, http.StatusForbidden, code, "%s: %s", path, body)
		code, body = stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: path})
		require.Equal(t, http.StatusOK, code, "%s: %s", path, body)
		assert.Contains(t, body, `"event":"share"`)
		assert.Contains(t, body, `"device":"tablet"`)
	}
	for _, req := range []matrixRequest{
		{method: http.MethodPost, path: "/api/v1/challenge-events", body: map[string]any{"challenge_number": 1, "event": "finish"}},
		{method: http.MethodPatch, path: "/api/v1/challenge-events/" + id, body: map[string]any{"event": "finish"}},
		{method: http.MethodDelete, path: "/api/v1/challenge-events/" + id},
	} {
		code, body := stack.do(t, mxAdmin, req)
		assert.Equal(t, http.StatusNotFound, code, "%s %s is not mounted: %s", req.method, req.path, body)
	}
	assert.Len(t, challengeEvents(t, stack.db), 1)
}
