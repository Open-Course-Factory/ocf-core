package authorization_tests

// Two levels per public challenge: one story, a discovery lab (ScenarioID) and
// an optional expert lab (ExpertScenarioID), each with its own steps and clock.

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	scenarioModels "soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"
)

// seedExpertLevel gives challenge number an expert level: a fresh public
// scenario of stepCount steps, running in the browser.
func seedExpertLevel(t *testing.T, db *gorm.DB, number, stepCount int) uuid.UUID {
	t.Helper()
	scenario := scenarioModels.Scenario{
		Name: "expert-" + uuid.NewString(), Title: "Expert", Machines: scenarioModels.MainMachineOn(&scenarioModels.MachineTemplate{InstanceType: "s"}), SourceType: "seed", CreatedByID: mxAdmin,
		Machine: scenarioModels.ScenarioMachineLocal, IsPublic: true,
	}
	for i := range stepCount {
		scenario.Steps = append(scenario.Steps, scenarioModels.ScenarioStep{Order: i, Title: "Step", TextContent: "Repair it"})
	}
	require.NoError(t, db.Create(&scenario).Error)
	require.NoError(t, db.Model(&scenarioModels.Challenge{}).Where("number = ?", number).
		Updates(map[string]any{"expert_scenario_id": scenario.ID, "expert_estimated_minutes": 25}).Error)
	return scenario.ID
}

// completedExpertRun is a completed guest run of challenge number's expert
// level, as completedGuestRun's: 100 s, two hints on its one step.
func completedExpertRun(t *testing.T, db *gorm.DB, number int) seededGuestRun {
	t.Helper()
	seedChallenge(t, db, number, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	return completedRunOf(t, db, seedExpertLevel(t, db, number, 1))
}

// completedRunOf is a completed guest run of scenarioID: 100 s, two hints.
func completedRunOf(t *testing.T, db *gorm.DB, scenarioID uuid.UUID) seededGuestRun {
	t.Helper()
	run := seedGuestRun(t, db, scenarioID)
	ready := time.Now().Add(-10 * time.Minute)
	done := ready.Add(100 * time.Second)
	require.NoError(t, db.Model(&scenarioModels.ScenarioSession{}).Where("id = ?", run.id).
		Updates(map[string]any{"status": "completed", "ready_at": ready, "completed_at": done}).Error)
	require.NoError(t, db.Model(&scenarioModels.ScenarioStepProgress{}).Where("session_id = ?", run.id).
		Updates(map[string]any{"status": "completed", "completed_at": done, "hints_revealed": 2}).Error)
	return run
}

func TestChallengeLevels_ExpertRun_TimedAndSignedAsAChallenge(t *testing.T) {
	stack := subscriberStack(t)
	run := completedExpertRun(t, stack.db, 7)

	assert.Regexp(t, `^145\.2\.`, resultShareOf(t, stack, run), "the expert run's hints cost what they cost on discovery")

	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("min_step_seconds", 200).Error)
	assert.Empty(t, resultShareOf(t, stack, run), "the challenge's minimum step time judges the expert run too")
}

func TestChallengeEntity_ExpertLevel_CheckedLikeDiscovery(t *testing.T) {
	stack := newMatrixStack(t)
	w := stack.freshWorld(t)
	markChallengeLabs(t, stack.db, w.scenPub, w.scenA)
	expert := scenarioModels.Scenario{Name: "expert", Title: "Expert", SourceType: "seed", CreatedByID: mxAdmin, IsPublic: true, Kind: scenarioModels.ScenarioKindChallenge}
	require.NoError(t, stack.db.Create(&expert).Error)
	body := map[string]any{
		"number": 12, "scenario_id": w.scenPub, "publish_at": "2026-11-29T08:00:00Z", "title_fr": "Le serveur",
		"expert_scenario_id": w.scenA, "expert_estimated_minutes": 30,
	}
	create := func() (int, string) {
		return stack.do(t, mxAdmin, matrixRequest{method: http.MethodPost, path: "/api/v1/challenges", body: body})
	}
	code, out := create()
	assert.Equal(t, http.StatusBadRequest, code, "an organization's scenario as expert: %s", out)
	body["expert_scenario_id"] = w.scenPub
	code, out = create()
	assert.Equal(t, http.StatusBadRequest, code, "the discovery scenario again: %s", out)
	body["expert_scenario_id"] = expert.ID
	code, out = create()
	require.Equal(t, http.StatusCreated, code, out)
	assert.Contains(t, out, `"expert_scenario_id":"`+expert.ID.String()+`"`)
	assert.Contains(t, out, `"expert_estimated_minutes":30`)

	var saved scenarioModels.Challenge
	require.NoError(t, stack.db.First(&saved, "number = 12").Error)
	require.NotNil(t, saved.ExpertScenarioID)
	assert.Equal(t, expert.ID, *saved.ExpertScenarioID)
	assert.Equal(t, 30, saved.ExpertEstimatedMinutes)

	patch := func(body map[string]any) (int, string) {
		return stack.do(t, mxAdmin, matrixRequest{method: http.MethodPatch, path: "/api/v1/challenges/" + saved.ID.String(), body: body})
	}
	code, out = patch(map[string]any{"scenario_id": expert.ID})
	assert.Equal(t, http.StatusBadRequest, code, "discovery moved onto the expert scenario: %s", out)
	code, out = patch(map[string]any{"expert_scenario_id": w.scenA})
	assert.Equal(t, http.StatusBadRequest, code, "expert moved onto an organization's scenario: %s", out)
	code, out = patch(map[string]any{"expert_scenario_id": uuid.Nil})
	require.Equal(t, http.StatusNoContent, code, out)
	var cleared scenarioModels.Challenge
	require.NoError(t, stack.db.First(&cleared, "number = 12").Error)
	assert.Nil(t, cleared.ExpertScenarioID, "the nil id takes the expert level away")

	body["number"], body["expert_scenario_id"] = 13, uuid.Nil
	code, out = create()
	require.Equal(t, http.StatusCreated, code, out)
	var discoveryOnly scenarioModels.Challenge
	require.NoError(t, stack.db.First(&discoveryOnly, "number = 13").Error)
	assert.Nil(t, discoveryOnly.ExpertScenarioID, "the nil id creates no expert level")
}

func TestPublicChallenges_ListTheirLevels(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-2*time.Hour))
	seedChallenge(t, stack.db, 2, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	seedExpertLevel(t, stack.db, 2, 3)

	type level struct {
		Level            string `json:"level"`
		StepCount        int    `json:"step_count"`
		EstimatedMinutes int    `json:"estimated_minutes"`
	}
	type challenge struct {
		Number    int     `json:"number"`
		StepCount int     `json:"step_count"`
		Levels    []level `json:"levels"`
	}
	discovery := level{Level: "discovery", StepCount: 1, EstimatedMinutes: 10}

	rec := getPublic(t, stack, "/api/v1/public/challenges/2")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var one challenge
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &one))
	assert.Equal(t, challenge{Number: 2, StepCount: 1, Levels: []level{discovery, {Level: "expert", StepCount: 3, EstimatedMinutes: 25}}}, one)

	rec = getPublic(t, stack, "/api/v1/public/challenges")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list struct {
		Challenges []challenge `json:"challenges"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Challenges, 2)
	assert.Equal(t, one, list.Challenges[0])
	assert.Equal(t, challenge{Number: 1, StepCount: 1, Levels: []level{discovery}}, list.Challenges[1], "no expert scenario, discovery only")
}

func TestStartChallenge_ChosenLevel(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	past := time.Now().Add(-time.Hour)
	discoveryID := seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, past)
	expertID := seedExpertLevel(t, stack.db, 1, 2)
	seedChallenge(t, stack.db, 2, scenarioModels.ScenarioMachineLocal, past)
	startedScenario := func(rec *httptest.ResponseRecorder) uuid.UUID {
		t.Helper()
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		var started struct {
			SessionID string `json:"session_id"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &started))
		var run scenarioModels.ScenarioSession
		require.NoError(t, stack.db.First(&run, "id = ?", started.SessionID).Error)
		return run.ScenarioID
	}

	openGuestChallenges(t, stack.db, true, roomySettings)
	assert.Equal(t, expertID, startedScenario(startChallengeFrom(t, stack, 1, `{"level":"expert"}`)))
	assert.Equal(t, discoveryID, startedScenario(startChallengeFrom(t, stack, 1, `{"level":"discovery"}`)))
	assert.Equal(t, discoveryID, startedScenario(startChallengeFrom(t, stack, 1, `{}`)), "no level is discovery")

	openGuestChallenges(t, stack.db, true, `{"cap":10,"per_ip_per_10min":1}`)
	fromFreshAddress := func(number int, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/public/challenges/"+strconv.Itoa(number)+"/start", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = net.JoinHostPort("198.51.100.77", "4000")
		rec := httptest.NewRecorder()
		stack.router.ServeHTTP(rec, req)
		return rec
	}
	assert.Equal(t, http.StatusBadRequest, fromFreshAddress(1, `{"level":"master"}`).Code)
	assert.Equal(t, http.StatusBadRequest, fromFreshAddress(2, `{"level":"expert"}`).Code, "challenge 2 has no expert level")
	assert.Equal(t, expertID, startedScenario(fromFreshAddress(1, `{"level":"expert"}`)), "a refused level is not charged to the address")
}

func TestChallengeResultShare_ExpertLevel_NamedWhereverTheResultShows(t *testing.T) {
	stack := subscriberStack(t)
	share := resultShareOf(t, stack, completedExpertRun(t, stack.db, 7))
	discoveryShare := resultShareOf(t, stack, completedGuestRun(t, stack.db, 8))

	sharedResult := func(number int, r string) map[string]any {
		rec := getPublic(t, stack, "/api/v1/public/challenges/"+strconv.Itoa(number)+"?r="+url.QueryEscape(r))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out struct {
			SharedResult map[string]any `json:"shared_result"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.SharedResult
	}
	assert.Equal(t, map[string]any{"seconds": float64(145), "hints": float64(2), "level": "expert"}, sharedResult(7, share))
	assert.Equal(t, map[string]any{"seconds": float64(145), "hints": float64(2), "level": "discovery"}, sharedResult(8, discoveryShare))
	assert.Nil(t, sharedResult(8, share), "an expert result of another challenge")

	og := getPublic(t, stack, "/api/v1/public/og?path=/challenges/7&r="+url.QueryEscape(share)).Body.String()
	assert.Contains(t, og, `<meta property="og:title" content="Défi #7 · Expert · Le serveur · 2 min 25, 2 indices">`)
	og = getPublic(t, stack, "/api/v1/public/og?path=/challenges/7&lang=en&r="+url.QueryEscape(share)).Body.String()
	assert.Contains(t, og, `<meta property="og:title" content="Challenge #7 · Expert · The server · 2 min 25, 2 hints">`)
	og = getPublic(t, stack, "/api/v1/public/og?path=/challenges/8&r="+url.QueryEscape(discoveryShare)).Body.String()
	assert.Contains(t, og, `<meta property="og:title" content="Défi #8 · Le serveur · 2 min 25, 2 indices">`, "discovery stays unnamed")

	expertCard := getPublic(t, stack, "/api/v1/public/challenges/7/result.png?r="+url.QueryEscape(share))
	require.Equal(t, http.StatusOK, expertCard.Code, expertCard.Body.String())
	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 7").Update("expert_scenario_id", nil).Error)
	assert.Equal(t, http.StatusNotFound, getPublic(t, stack, "/api/v1/public/challenges/7/result.png?r="+url.QueryEscape(share)).Code,
		"the expert result holds only while the challenge has that level")
}

func TestSessionInfo_NamesTheChallengeLevelOfTheRun(t *testing.T) {
	stack := subscriberStack(t)
	levelOf := func(run seededGuestRun) any {
		code, body := stack.do(t, run.token, matrixRequest{method: http.MethodGet, path: "/api/v1/scenario-sessions/" + run.id.String() + "/info"})
		require.Equal(t, http.StatusOK, code, body)
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(body), &out))
		return out["challenge_level"]
	}
	assert.Equal(t, "expert", levelOf(completedExpertRun(t, stack.db, 7)))
	assert.Equal(t, "discovery", levelOf(completedGuestRun(t, stack.db, 8)))

	lab := scenarioModels.Scenario{Name: "lab", Title: "Lab", SourceType: "seed", CreatedByID: mxAdmin, IsPublic: true}
	require.NoError(t, stack.db.Create(&lab).Error)
	assert.Nil(t, levelOf(seedGuestRun(t, stack.db, lab.ID)), "a lab that is no challenge's has no level")
}

func TestChallengeEvents_ServerCountsCarryTheLevel(t *testing.T) {
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 5, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	seedExpertLevel(t, stack.db, 5, 1)

	openGuestChallenges(t, stack.db, true, roomySettings)
	require.Equal(t, http.StatusCreated, startChallengeFrom(t, stack, 5, `{"device":"phone"}`).Code)
	rec := startChallengeFrom(t, stack, 5, `{"device":"tablet","level":"expert"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var started struct {
		SessionID string `json:"session_id"`
		Token     string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &started))
	var expertRun scenarioModels.ScenarioSession
	require.NoError(t, stack.db.First(&expertRun, "id = ?", started.SessionID).Error)
	finishRun(t, stack, started.Token, expertRun)
	openGuestChallenges(t, stack.db, true, `{"cap":0,"per_ip_per_10min":100}`)
	require.Equal(t, http.StatusServiceUnavailable, startChallengeFrom(t, stack, 5, `{"device":"tablet","level":"expert"}`).Code)
	require.Equal(t, http.StatusNoContent, postChallengeEvent(t, stack, 5, `{"event":"view","detail":"direct","device":"phone"}`))

	var counted []string
	for _, e := range challengeEvents(t, stack.db) {
		counted = append(counted, e.Event+" "+e.Device+" "+e.Level)
	}
	assert.Equal(t, []string{
		"start phone discovery", "start tablet expert", "ready tablet expert", "finish tablet expert", "full tablet expert", "view phone ",
	}, counted, "the server knows the level; the browser's events carry none")

	code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: "/api/v1/challenge-stats"})
	require.Equal(t, http.StatusOK, code, body)
	var stats struct {
		Challenges []struct {
			ByLevel []map[string]any `json:"by_level"`
		} `json:"challenges"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &stats))
	require.Len(t, stats.Challenges, 1)
	assert.Equal(t, []map[string]any{
		{"level": "discovery", "start": float64(1), "ready": float64(0), "finish": float64(0)},
		{"level": "expert", "start": float64(1), "ready": float64(1), "finish": float64(1)},
	}, stats.Challenges[0].ByLevel)
}

func TestChallengeSubscriberResults_OnePerLevel(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	subscriber := confirmedSubscriber(t, stack.db, mailer, "fan@example.com", "fr")
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)
	keep := func(run seededGuestRun) {
		t.Helper()
		require.NoError(t, subscriptions.Subscribe("fan@example.com", "fr", run.token))
		out, err := subscriptions.Confirm(linkToken(t, subscriber))
		require.NoError(t, err)
		require.NotNil(t, out.ResultKept)
	}
	keep(completedExpertRun(t, stack.db, 7))
	var challenge scenarioModels.Challenge
	require.NoError(t, stack.db.First(&challenge, "number = 7").Error)
	keep(completedRunOf(t, stack.db, challenge.ScenarioID))
	keep(completedRunOf(t, stack.db, challenge.ScenarioID))

	results := postPublic(t, stack, "/api/v1/public/challenge-subscribers/results", "203.0.113.2", map[string]any{"token": linkToken(t, subscriber)})
	require.Equal(t, http.StatusOK, results.Code, results.Body.String())
	var out struct {
		Results []map[string]any `json:"results"`
	}
	require.NoError(t, json.Unmarshal(results.Body.Bytes(), &out))
	var levels []any
	for _, result := range out.Results {
		assert.EqualValues(t, 7, result["number"])
		levels = append(levels, result["level"])
	}
	assert.ElementsMatch(t, []any{"discovery", "expert"}, levels, "a new discovery time replaces the discovery one only")
}

func TestDropSubscriberResultNumberIndex_LetsASecondLevelBeKept(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	require.NoError(t, stack.db.Exec("CREATE UNIQUE INDEX idx_challenge_subscriber_result ON challenge_subscriber_results (subscriber_id, number)").Error)
	subscriberID := uuid.New()
	keep := func(level string) error {
		return stack.db.Create(&scenarioModels.ChallengeSubscriberResult{
			ID: uuid.New(), SubscriberID: subscriberID, Number: 3, Level: level, CompletedAt: time.Now(),
		}).Error
	}
	require.NoError(t, keep("discovery"))
	require.Error(t, keep("expert"), "the index of a database from before the levels")

	scenarioModels.DropSubscriberResultNumberIndex(stack.db)
	scenarioModels.DropSubscriberResultNumberIndex(stack.db)
	assert.NoError(t, keep("expert"))
	assert.Error(t, keep("expert"), "still one per level")
}

func TestChallengeResultCard_NamesTheExpertLevel(t *testing.T) {
	stack := subscriberStack(t)
	expertShare := resultShareOf(t, stack, completedExpertRun(t, stack.db, 7))
	var challenge scenarioModels.Challenge
	require.NoError(t, stack.db.First(&challenge, "number = 7").Error)
	discoveryShare := resultShareOf(t, stack, completedRunOf(t, stack.db, challenge.ScenarioID))
	card := func(share string) []byte {
		rec := getPublic(t, stack, "/api/v1/public/challenges/7/result.png?r="+url.QueryEscape(share))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Body.Bytes()
	}
	assert.NotEqual(t, card(discoveryShare), card(expertShare), "same time, same hints: only the level's name differs")
}

func TestPublicChallenges_SayHowManyRunsWereSolved(t *testing.T) {
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-2*time.Hour))
	seedChallenge(t, stack.db, 2, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	for _, e := range []scenarioModels.ChallengeEvent{
		{ChallengeNumber: 2, Event: "finish", Level: "discovery"},
		{ChallengeNumber: 2, Event: "finish", Level: "expert"},
		{ChallengeNumber: 2, Event: "start", Level: "discovery"},
		{ChallengeNumber: 1, Event: "finish", Level: "discovery"},
	} {
		require.NoError(t, stack.db.Create(&e).Error)
	}

	rec := getPublic(t, stack, "/api/v1/public/challenges")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list struct {
		Challenges []struct {
			Number      int   `json:"number"`
			SolvedCount int64 `json:"solved_count"`
		} `json:"challenges"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Challenges, 2)
	assert.Equal(t, int64(2), list.Challenges[0].SolvedCount, "both levels' finished runs, not the starts")
	assert.Equal(t, int64(1), list.Challenges[1].SolvedCount)
}
