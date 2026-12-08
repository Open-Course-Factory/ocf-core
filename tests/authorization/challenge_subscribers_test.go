package authorization_tests

// The public challenges' mailing list: a double opt-in sign-up that may keep a
// guest run's time, links carrying one token per address, and the weekly mail.

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/auth/casdoor"
	emailServices "soli/formations/src/email/services"
	scenarioModels "soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"
)

type sentMail struct {
	to, subject, html, text string
	headers                 map[string]string
}

// recordingMailer keeps what it is asked to send; failing makes it refuse.
// attempts counts every send it was asked for, refused or not.
type recordingMailer struct {
	sent     []sentMail
	failing  bool
	attempts int
}

func (m *recordingMailer) SendAlternativeEmail(to, subject, html, text string, headers map[string]string) error {
	m.attempts++
	if m.failing {
		return errors.New("smtp down")
	}
	m.sent = append(m.sent, sentMail{to, subject, html, text, headers})
	return nil
}

func subscriberStack(t *testing.T) *matrixStack {
	t.Helper()
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	t.Setenv("CHALLENGE_LINK_KEY", "link-test-key-of-at-least-32-bytes")
	t.Setenv("FRONTEND_URL", "https://app.example.com")
	stack := newMatrixStack(t)
	stack.freshWorld(t)
	emailServices.InitDefaultTemplates(stack.db)
	return stack
}

func postPublic(t *testing.T, stack *matrixStack, path, address string, body any) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = net.JoinHostPort(address, "4000")
	rec := httptest.NewRecorder()
	stack.router.ServeHTTP(rec, req)
	return rec
}

func subscriberOf(t *testing.T, db *gorm.DB, email string) scenarioModels.ChallengeSubscriber {
	t.Helper()
	var subscriber scenarioModels.ChallengeSubscriber
	require.NoError(t, db.Where("email = ?", email).First(&subscriber).Error)
	return subscriber
}

func linkToken(t *testing.T, subscriber scenarioModels.ChallengeSubscriber) string {
	t.Helper()
	token, err := scenarioServices.ChallengeSubscriberToken(&subscriber)
	require.NoError(t, err)
	return token
}

// completedGuestRun is a finished guest run of challenge number: 100 s, two hints.
func completedGuestRun(t *testing.T, db *gorm.DB, number int) seededGuestRun {
	t.Helper()
	scenarioID := seedChallenge(t, db, number, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour))
	run := seedGuestRun(t, db, scenarioID)
	ready := time.Now().Add(-10 * time.Minute)
	done := ready.Add(100 * time.Second)
	require.NoError(t, db.Model(&scenarioModels.ScenarioSession{}).Where("id = ?", run.id).
		Updates(map[string]any{"status": "completed", "ready_at": ready, "completed_at": done}).Error)
	require.NoError(t, db.Model(&scenarioModels.ScenarioStepProgress{}).Where("session_id = ?", run.id).
		Updates(map[string]any{"status": "completed", "completed_at": done, "hints_revealed": 2}).Error)
	return run
}

func confirmedSubscriber(t *testing.T, db *gorm.DB, mailer *recordingMailer, email, lang string) scenarioModels.ChallengeSubscriber {
	t.Helper()
	subscriptions := scenarioServices.NewChallengeSubscriptions(db, mailer)
	require.NoError(t, subscriptions.Subscribe(email, lang, ""))
	_, err := subscriptions.Confirm(linkToken(t, subscriberOf(t, db, email)))
	require.NoError(t, err)
	return subscriberOf(t, db, email)
}

// Whatever the address's state, the answer is the same: nobody can probe the list.
func TestChallengeSubscribe_AlwaysAccepted_WhateverTheAddress(t *testing.T) {
	stack := subscriberStack(t)
	confirmedSubscriber(t, stack.db, &recordingMailer{}, "known@example.com", "fr")

	for _, email := range []string{"new@example.com", "new@example.com", "known@example.com", "KNOWN@example.com"} {
		rec := postPublic(t, stack, "/api/v1/public/challenge-subscribers", "203.0.113.1", map[string]any{"email": email, "lang": "fr"})
		assert.Equal(t, http.StatusAccepted, rec.Code, email)
		assert.JSONEq(t, `{"status":"pending"}`, rec.Body.String(), email)
	}
	var count int64
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeSubscriber{}).Count(&count).Error)
	assert.EqualValues(t, 2, count, "one row per address, lower-cased")

	rec := postPublic(t, stack, "/api/v1/public/challenge-subscribers", "203.0.113.9", map[string]any{"email": "not an address", "lang": "fr"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = postPublic(t, stack, "/api/v1/public/challenge-subscribers", "203.0.113.9", map[string]any{"email": "x@example.com", "lang": "de"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestChallengeSubscribe_MailsTheConfirmationLink_ConfirmedAddressGetsNothing(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)

	require.NoError(t, subscriptions.Subscribe("Learner@Example.com", "en", ""))
	require.Len(t, mailer.sent, 1)
	token := linkToken(t, subscriberOf(t, stack.db, "learner@example.com"))
	assert.Equal(t, "learner@example.com", mailer.sent[0].to)
	assert.Equal(t, "Confirm your address", mailer.sent[0].subject)
	assert.Contains(t, mailer.sent[0].html, "https://app.example.com/challenges/confirm?t="+token)
	assert.Contains(t, mailer.sent[0].text, "https://app.example.com/challenges/confirm?t="+token)
	assert.Equal(t, "<https://app.example.com/challenges/unsubscribe?t="+token+">", mailer.sent[0].headers["List-Unsubscribe"])

	_, err := subscriptions.Confirm(token)
	require.NoError(t, err)
	require.NoError(t, subscriptions.Subscribe("learner@example.com", "en", ""))
	assert.Len(t, mailer.sent, 1, "a confirmed address asking again gets nothing")
}

// The release day is each challenge's publish_at, so no mail names a weekday.
func TestChallengeConfirmationMail_NamesNoWeekday(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)
	require.NoError(t, subscriptions.Subscribe("fr@example.com", "fr", ""))
	require.NoError(t, subscriptions.Subscribe("en@example.com", "en", ""))

	require.Len(t, mailer.sent, 2)
	for _, mail := range mailer.sent {
		assert.NotContains(t, strings.ToLower(mail.text), "lundi", mail.to)
		assert.NotContains(t, strings.ToLower(mail.text), "monday", mail.to)
	}
}

func TestChallengeConfirm_ConfirmsAndKeepsACopyOfTheRun(t *testing.T) {
	stack := subscriberStack(t)
	run := completedGuestRun(t, stack.db, 1)
	mailer := &recordingMailer{}
	require.NoError(t, scenarioServices.NewChallengeSubscriptions(stack.db, mailer).Subscribe("runner@example.com", "fr", run.token))
	require.Len(t, mailer.sent, 1)
	assert.Contains(t, mailer.sent[0].text, "garder votre temps sur le défi #1")
	pending := subscriberOf(t, stack.db, "runner@example.com")
	assert.Nil(t, pending.ConfirmedAt)
	var none int64
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeSubscriberResult{}).Count(&none).Error)
	assert.Zero(t, none, "nothing is kept before the confirmation")

	rec := postPublic(t, stack, "/api/v1/public/challenge-subscribers/confirm", "203.0.113.2", map[string]any{"token": linkToken(t, pending)})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"email":"r***@example.com","result_kept":{"number":1}}`, rec.Body.String())

	confirmed := subscriberOf(t, stack.db, "runner@example.com")
	assert.NotNil(t, confirmed.ConfirmedAt)
	assert.Nil(t, confirmed.PendingSessionID)
	// The guest's run goes with the 30-day purge; the kept time must not.
	require.NoError(t, stack.db.Unscoped().Where("session_id = ?", run.id).Delete(&scenarioModels.ScenarioStepProgress{}).Error)
	require.NoError(t, stack.db.Unscoped().Where("id = ?", run.id).Delete(&scenarioModels.ScenarioSession{}).Error)

	results := postPublic(t, stack, "/api/v1/public/challenge-subscribers/results", "203.0.113.2", map[string]any{"token": linkToken(t, confirmed)})
	require.Equal(t, http.StatusOK, results.Code, results.Body.String())
	assert.Equal(t, "no-store", results.Header().Get("Cache-Control"))
	var out struct {
		Results []map[string]any `json:"results"`
	}
	require.NoError(t, json.Unmarshal(results.Body.Bytes(), &out))
	require.Len(t, out.Results, 1)
	assert.EqualValues(t, 1, out.Results[0]["number"])
	assert.Equal(t, "Le serveur", out.Results[0]["title_fr"])
	assert.Equal(t, "The server", out.Results[0]["title_en"])
	assert.EqualValues(t, 100+15+30, out.Results[0]["duration_seconds"], "the time kept includes its hints' penalty")
	assert.EqualValues(t, 2, out.Results[0]["hints_used"])
	assert.Equal(t, true, out.Results[0]["plausible"])
	assert.NotEmpty(t, out.Results[0]["completed_at"])

	again := postPublic(t, stack, "/api/v1/public/challenge-subscribers/confirm", "203.0.113.2", map[string]any{"token": linkToken(t, confirmed)})
	assert.JSONEq(t, `{"email":"r***@example.com","result_kept":null}`, again.Body.String(), "a second click keeps nothing new")
}

// A confirmed address cannot have a time added without its owner's click.
func TestChallengeSubscribe_ConfirmedAddressWithARun_AsksToKeepIt(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	subscriber := confirmedSubscriber(t, stack.db, mailer, "fan@example.com", "en")
	run := completedGuestRun(t, stack.db, 1)

	require.NoError(t, scenarioServices.NewChallengeSubscriptions(stack.db, mailer).Subscribe("fan@example.com", "en", run.token))
	require.Len(t, mailer.sent, 2)
	assert.Equal(t, "Keep your time on challenge #1", mailer.sent[1].subject)
	var kept int64
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeSubscriberResult{}).Count(&kept).Error)
	assert.Zero(t, kept)

	out, err := scenarioServices.NewChallengeSubscriptions(stack.db, mailer).Confirm(linkToken(t, subscriber))
	require.NoError(t, err)
	require.NotNil(t, out.ResultKept)
	assert.Equal(t, 1, out.ResultKept.Number)
}

// A run token is a guest token of a completed run, still good a day after expiry.
func TestChallengeSubscribe_RunToken(t *testing.T) {
	stack := subscriberStack(t)
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, &recordingMailer{})
	run := completedGuestRun(t, stack.db, 1)

	expired, err := casdoor.IssueGuestToken(run.guestID, run.id.String(), time.Now().Add(-23*time.Hour))
	require.NoError(t, err)
	assert.NoError(t, subscriptions.Subscribe("late@example.com", "fr", expired), "within the 24 h grace")

	tooLate, err := casdoor.IssueGuestToken(run.guestID, run.id.String(), time.Now().Add(-25*time.Hour))
	require.NoError(t, err)
	assert.ErrorIs(t, subscriptions.Subscribe("later@example.com", "fr", tooLate), scenarioServices.ErrInvalidRunToken)

	open := seedGuestRun(t, stack.db, seedChallenge(t, stack.db, 2, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Hour)))
	assert.ErrorIs(t, subscriptions.Subscribe("open@example.com", "fr", open.token), scenarioServices.ErrInvalidRunToken,
		"a run still going has no time to keep")
	assert.ErrorIs(t, subscriptions.Subscribe("forged@example.com", "fr", "not-a-token"), scenarioServices.ErrInvalidRunToken)

	rec := postPublic(t, stack, "/api/v1/public/challenge-subscribers", "203.0.113.3",
		map[string]any{"email": "forged@example.com", "lang": "fr", "run_token": "not-a-token"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestChallengeSubscriberLinks_UnknownToken_NotFound(t *testing.T) {
	stack := subscriberStack(t)
	for _, path := range []string{"/api/v1/public/challenge-subscribers/confirm", "/api/v1/public/challenge-subscribers/unsubscribe",
		"/api/v1/public/challenge-subscribers/results"} {
		for _, token := range []string{"nope", ""} {
			rec := postPublic(t, stack, path, "203.0.113.4", map[string]any{"token": token})
			assert.Equal(t, http.StatusNotFound, rec.Code, "%s %q", path, token)
		}
	}
}

func TestChallengeUnsubscribe_DeletesTheAddressAndItsTimes(t *testing.T) {
	stack := subscriberStack(t)
	run := completedGuestRun(t, stack.db, 1)
	mailer := &recordingMailer{}
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)
	require.NoError(t, subscriptions.Subscribe("leaving@example.com", "fr", run.token))
	token := linkToken(t, subscriberOf(t, stack.db, "leaving@example.com"))
	_, err := subscriptions.Confirm(token)
	require.NoError(t, err)
	staying := confirmedSubscriber(t, stack.db, mailer, "staying@example.com", "fr")

	rec := postPublic(t, stack, "/api/v1/public/challenge-subscribers/unsubscribe", "203.0.113.5", map[string]any{"token": token})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var subscribers []scenarioModels.ChallengeSubscriber
	require.NoError(t, stack.db.Find(&subscribers).Error)
	require.Len(t, subscribers, 1)
	assert.Equal(t, staying.ID, subscribers[0].ID)
	var results int64
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeSubscriberResult{}).Count(&results).Error)
	assert.Zero(t, results)
	assert.Equal(t, http.StatusNotFound,
		postPublic(t, stack, "/api/v1/public/challenge-subscribers/unsubscribe", "203.0.113.5", map[string]any{"token": token}).Code)
}

func TestChallengeWeeklyMail_NewestOnce_ConfirmedOnly(t *testing.T) {
	stack := subscriberStack(t)
	run := completedGuestRun(t, stack.db, 1)
	mailer := &recordingMailer{}
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)
	require.NoError(t, subscriptions.Subscribe("reader@example.com", "fr", run.token))
	_, err := subscriptions.Confirm(linkToken(t, subscriberOf(t, stack.db, "reader@example.com")))
	require.NoError(t, err)
	require.NoError(t, subscriptions.Subscribe("pending@example.com", "en", ""))
	require.Equal(t, 1, subscriberOf(t, stack.db, "reader@example.com").LastSentNumber, "a new address starts after the challenges already out")

	require.NoError(t, subscriptions.SendWeekly(time.Now()))
	mailer.sent = nil
	seedChallenge(t, stack.db, 2, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Minute))
	require.NoError(t, stack.db.Model(&scenarioModels.Challenge{}).Where("number = 2").
		Updates(map[string]any{"title_fr": "Plus personne n'entre en SSH", "hook_fr": "Rouvrez la porte.", "estimated_minutes": 12}).Error)
	seedChallenge(t, stack.db, 3, scenarioModels.ScenarioMachineLocal, time.Now().Add(time.Hour))

	require.NoError(t, subscriptions.SendWeekly(time.Now()))
	require.NoError(t, subscriptions.SendWeekly(time.Now()))

	require.Len(t, mailer.sent, 1, "once, to the confirmed address only, for the newest published challenge")
	mail := mailer.sent[0]
	token := linkToken(t, subscriberOf(t, stack.db, "reader@example.com"))
	assert.Equal(t, "reader@example.com", mail.to)
	assert.Equal(t, "Défi #2 : Plus personne n'entre en SSH", mail.subject)
	for _, part := range []string{mail.html, mail.text} {
		assert.Contains(t, part, "https://www.labinux.com/challenges/2?src=mail", "the page counts the visit as coming from the mail")
		assert.Contains(t, part, "https://app.example.com/challenges/my-times?t="+token)
		assert.Contains(t, part, "https://app.example.com/challenges/unsubscribe?t="+token)
		assert.Contains(t, part, "12 minutes.")
		assert.Contains(t, part, "La semaine dernière, vous avez résolu le défi #1 en 2 min 25.", "100 s plus 45 s for two hints")
	}
	assert.True(t, strings.Contains(mail.html, "Rouvrez la porte."))
	assert.Equal(t, "<https://app.example.com/challenges/unsubscribe?t="+token+">", mail.headers["List-Unsubscribe"])
	assert.Equal(t, 2, subscriberOf(t, stack.db, "reader@example.com").LastSentNumber)
}

// A mail that fails is not marked as sent: a run ten minutes later tries again.
func TestChallengeWeeklyMail_SendFails_TriedAgain(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	confirmedSubscriber(t, stack.db, mailer, "retry@example.com", "en")
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Minute))
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)
	mailer.sent = nil

	mailer.failing = true
	require.NoError(t, subscriptions.SendWeekly(time.Now()))
	assert.Equal(t, 0, subscriberOf(t, stack.db, "retry@example.com").LastSentNumber)

	mailer.failing = false
	require.NoError(t, subscriptions.SendWeekly(time.Now().Add(scenarioServices.WeeklyMailRetryDelay)))
	require.Len(t, mailer.sent, 1)
	assert.Zero(t, subscriberOf(t, stack.db, "retry@example.com").WeeklyFailedAttempts, "a success clears the failures")
	assert.Equal(t, "Challenge #1: The server", mailer.sent[0].subject)
}

// An address that keeps failing is tried three times, ten minutes apart at
// least, then given up on for this challenge: counted once as failed, and
// marked as told, so the next challenge still goes out to it.
func TestChallengeWeeklyMail_AlwaysFailing_ThreeAttemptsThenGivenUp(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	confirmedSubscriber(t, stack.db, mailer, "bounce@example.com", "fr")
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Minute))
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)
	mailer.failing, mailer.attempts = true, 0

	start := time.Now()
	for _, after := range []time.Duration{0, time.Minute, 11 * time.Minute, 21 * time.Minute, 31 * time.Minute} {
		require.NoError(t, subscriptions.SendWeekly(start.Add(after)))
	}

	assert.Equal(t, 3, mailer.attempts, "at t, t+11 min and t+21 min only")
	assert.Equal(t, 1, subscriberOf(t, stack.db, "bounce@example.com").LastSentNumber, "given up on challenge #1")
	mailing := mailingOf(t, stack.db, 1)
	assert.Equal(t, 0, mailing.Recipients)
	assert.Equal(t, 1, mailing.Failed, "one address given up on, not one per attempt")
}

// Failures on a challenge do not eat into the next one's attempts.
func TestChallengeWeeklyMail_NewChallenge_AttemptsStartAgain(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	confirmedSubscriber(t, stack.db, mailer, "bounce@example.com", "fr")
	start := time.Now()
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, start.Add(-time.Minute))
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)
	mailer.failing, mailer.attempts = true, 0

	require.NoError(t, subscriptions.SendWeekly(start))
	require.NoError(t, subscriptions.SendWeekly(start.Add(11*time.Minute)))
	seedChallenge(t, stack.db, 2, scenarioModels.ScenarioMachineLocal, start.Add(15*time.Minute))
	for _, after := range []time.Duration{16, 26, 36, 46} {
		require.NoError(t, subscriptions.SendWeekly(start.Add(after*time.Minute)))
	}

	assert.Equal(t, 2+3, mailer.attempts, "two on #1, then three on #2")
	assert.Equal(t, 2, subscriberOf(t, stack.db, "bounce@example.com").LastSentNumber)
	assert.Equal(t, 1, mailingOf(t, stack.db, 2).Failed)
}

func mailingOf(t *testing.T, db *gorm.DB, number int) scenarioModels.ChallengeMailing {
	t.Helper()
	var mailing scenarioModels.ChallengeMailing
	require.NoError(t, db.Where("number = ?", number).First(&mailing).Error)
	return mailing
}

// Each run that mails someone adds the addresses mailed to the challenge's
// mailing row; a run that only met failures to retry, or nobody due, writes nothing.
func TestChallengeWeeklyMail_RecordsTheMailingCounts(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	confirmedSubscriber(t, stack.db, mailer, "first@example.com", "fr")
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Minute))
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)
	start := time.Now()

	mailer.failing = true
	require.NoError(t, subscriptions.SendWeekly(start))
	var rows int64
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeMailing{}).Count(&rows).Error)
	assert.Zero(t, rows, "a failure to retry is not counted yet")

	mailer.failing = false
	require.NoError(t, subscriptions.SendWeekly(start.Add(scenarioServices.WeeklyMailRetryDelay)))
	firstRun := mailingOf(t, stack.db, 1)
	assert.Equal(t, 1, firstRun.Recipients)
	assert.Zero(t, firstRun.Failed)

	confirmedSubscriber(t, stack.db, mailer, "second@example.com", "en")
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeSubscriber{}).Where("email = ?", "second@example.com").Update("last_sent_number", 0).Error)
	require.NoError(t, subscriptions.SendWeekly(start.Add(20*time.Minute)))
	require.NoError(t, subscriptions.SendWeekly(start.Add(21*time.Minute)))

	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeMailing{}).Count(&rows).Error)
	assert.EqualValues(t, 1, rows, "one row per challenge")
	mailing := mailingOf(t, stack.db, 1)
	assert.Equal(t, 2, mailing.Recipients)
	assert.True(t, mailing.StartedAt.Equal(firstRun.StartedAt), "the first counted run started the mailing")
	assert.True(t, mailing.LastSentAt.After(firstRun.LastSentAt))
}

func TestPurgeUnconfirmedChallengeSubscribers_AfterAWeek(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)
	require.NoError(t, subscriptions.Subscribe("stale@example.com", "fr", ""))
	require.NoError(t, subscriptions.Subscribe("fresh@example.com", "fr", ""))
	confirmedSubscriber(t, stack.db, mailer, "kept@example.com", "fr")
	eightDaysAgo := time.Now().Add(-8 * 24 * time.Hour)
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeSubscriber{}).
		Where("email IN ?", []string{"stale@example.com", "kept@example.com"}).Update("created_at", eightDaysAgo).Error)

	require.NoError(t, scenarioServices.PurgeUnconfirmedChallengeSubscribers(stack.db, time.Now().Add(-scenarioServices.UnconfirmedSubscriberRetention)))

	var left []string
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeSubscriber{}).Order("email").Pluck("email", &left).Error)
	assert.Equal(t, []string{"fresh@example.com", "kept@example.com"}, left)
}

func TestChallengeSubscribe_RateLimitedPerAddress(t *testing.T) {
	stack := subscriberStack(t)
	openGuestChallenges(t, stack.db, true, `{"subscribes_per_ip_per_10min":2}`)
	subscribe := func(address string) int {
		return postPublic(t, stack, "/api/v1/public/challenge-subscribers", address,
			map[string]any{"email": uuid.NewString() + "@example.com", "lang": "fr"}).Code
	}
	assert.Equal(t, http.StatusAccepted, subscribe("198.51.100.7"))
	assert.Equal(t, http.StatusAccepted, subscribe("198.51.100.7"))
	assert.Equal(t, http.StatusTooManyRequests, subscribe("198.51.100.7"))
	assert.Equal(t, http.StatusAccepted, subscribe("198.51.100.8"), "another address has its own allowance")
}

// An address is mailed its confirmation once per cooldown, however many
// sign-ups name it: nobody can flood someone's inbox through the list.
func TestChallengeSubscribe_ConfirmationMailedOncePerCooldown(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	subscriptions := scenarioServices.NewChallengeSubscriptions(stack.db, mailer)

	require.NoError(t, subscriptions.Subscribe("victim@example.com", "fr", ""))
	require.NoError(t, subscriptions.Subscribe("victim@example.com", "fr", ""))
	require.NoError(t, subscriptions.Subscribe("victim@example.com", "en", ""))
	assert.Len(t, mailer.sent, 1, "one mail within the cooldown")

	past := time.Now().Add(-scenarioServices.ConfirmationResendCooldown - time.Minute)
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeSubscriber{}).Where("email = ?", "victim@example.com").
		Update("confirmation_sent_at", past).Error)
	require.NoError(t, subscriptions.Subscribe("victim@example.com", "fr", ""))
	assert.Len(t, mailer.sent, 2, "mailed again once the cooldown is over")
}

// A mail client's one-click unsubscribe (RFC 8058) posts a form to the link
// the List-Unsubscribe header names, the token in its query.
func TestChallengeUnsubscribe_OneClick(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	subscriber := confirmedSubscriber(t, stack.db, mailer, "oneclick@example.com", "fr")
	token := linkToken(t, subscriber)
	require.NotEmpty(t, mailer.sent)
	assert.Equal(t, "List-Unsubscribe=One-Click", mailer.sent[0].headers["List-Unsubscribe-Post"])

	oneClick := func() int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/public/challenge-subscribers/one-click?t="+url.QueryEscape(token),
			strings.NewReader("List-Unsubscribe=One-Click"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		stack.router.ServeHTTP(rec, req)
		return rec.Code
	}
	assert.Equal(t, http.StatusOK, oneClick())
	var left int64
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeSubscriber{}).Where("email = ?", "oneclick@example.com").Count(&left).Error)
	assert.Zero(t, left)
	assert.Equal(t, http.StatusOK, oneClick(), "a second click finds the address already gone, and says nothing more")
}

// The mailed links are derived under their own key, never the guest one: the
// guest key must stay free to rotate.
func TestChallengeLinks_WithoutTheirKey_SignUpClosedAndNoWeeklyMail(t *testing.T) {
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	subscriber := confirmedSubscriber(t, stack.db, mailer, "reader@example.com", "fr")
	seedChallenge(t, stack.db, 1, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Minute))
	mailer.sent = nil

	for _, key := range []string{"", "too-short"} {
		t.Setenv("CHALLENGE_LINK_KEY", key)
		rec := postPublic(t, stack, "/api/v1/public/challenge-subscribers", "192.0.2.10", map[string]any{"email": "new@example.com", "lang": "fr"})
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "key %q", key)
		assert.ErrorIs(t, scenarioServices.NewChallengeSubscriptions(stack.db, mailer).SendWeekly(time.Now()), scenarioServices.ErrChallengeLinksDisabled)
	}
	assert.Empty(t, mailer.sent)
	assert.Equal(t, subscriber.LastSentNumber, subscriberOf(t, stack.db, "reader@example.com").LastSentNumber, "nobody is marked as sent")
}

func TestChallengeSubscriberToken_DoesNotDependOnTheGuestKey(t *testing.T) {
	t.Setenv("CHALLENGE_LINK_KEY", "link-test-key-of-at-least-32-bytes")
	subscriber := scenarioModels.ChallengeSubscriber{TokenSeed: "seed"}
	t.Setenv("GUEST_TOKEN_KEY", guestTestKey)
	before := linkToken(t, subscriber)
	t.Setenv("GUEST_TOKEN_KEY", "another-guest-key-of-at-least-32-bytes")
	assert.Equal(t, before, linkToken(t, subscriber), "rotating the guest key keeps every mailed link")
	t.Setenv("GUEST_TOKEN_KEY", "")
	assert.Equal(t, before, linkToken(t, subscriber))
}

func TestChallengeSubscriberEntities_AdminReadsWithoutTokens_MemberRefused_NoGenericWrites(t *testing.T) {
	stack := subscriberStack(t)
	subscriber := confirmedSubscriber(t, stack.db, &recordingMailer{}, "reader@example.com", "fr")
	result := scenarioModels.ChallengeSubscriberResult{ID: uuid.New(), SubscriberID: subscriber.ID, Number: 1, HintsUsed: 2, CompletedAt: time.Now()}
	require.NoError(t, stack.db.Create(&result).Error)

	for collection, id := range map[string]string{
		"/api/v1/challenge-subscribers":        subscriber.ID.String(),
		"/api/v1/challenge-subscriber-results": result.ID.String(),
	} {
		for _, path := range []string{collection, collection + "/" + id} {
			code, body := stack.do(t, mxLearner, matrixRequest{method: http.MethodGet, path: path})
			assert.Equal(t, http.StatusForbidden, code, "%s: %s", path, body)
			code, body = stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: path})
			require.Equal(t, http.StatusOK, code, "%s: %s", path, body)
			assert.Contains(t, body, id)
			assert.NotContains(t, body, "token", "%s: the link token derives from the seed, so neither leaves the server", path)
		}
		for _, req := range []matrixRequest{
			{method: http.MethodPost, path: collection, body: map[string]any{}},
			{method: http.MethodPatch, path: collection + "/" + id, body: map[string]any{}},
			{method: http.MethodDelete, path: collection + "/" + id},
		} {
			code, body := stack.do(t, mxAdmin, req)
			assert.Equal(t, http.StatusNotFound, code, "%s %s is not mounted: %s", req.method, req.path, body)
		}
	}
	code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: "/api/v1/challenge-subscribers/" + subscriber.ID.String()})
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"email":"reader@example.com"`)
}

func TestChallengeMailingEntity_AdminReads_MemberRefused_NoGenericWrites(t *testing.T) {
	stack := subscriberStack(t)
	sentAt := time.Date(2026, 12, 8, 9, 0, 30, 0, time.UTC)
	mailing := scenarioModels.ChallengeMailing{ID: uuid.New(), Number: 4, StartedAt: sentAt, LastSentAt: sentAt.Add(time.Minute), Recipients: 12, Failed: 1}
	require.NoError(t, stack.db.Create(&mailing).Error)
	collection, item := "/api/v1/challenge-mailings", "/api/v1/challenge-mailings/"+mailing.ID.String()

	for _, path := range []string{collection, item} {
		code, body := stack.do(t, mxLearner, matrixRequest{method: http.MethodGet, path: path})
		assert.Equal(t, http.StatusForbidden, code, "%s: %s", path, body)
	}
	code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: item})
	require.Equal(t, http.StatusOK, code, body)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	assert.Equal(t, map[string]any{
		"id": mailing.ID.String(), "number": float64(4), "started_at": "2026-12-08T09:00:30Z",
		"last_sent_at": "2026-12-08T09:01:30Z", "recipients": float64(12), "failed": float64(1),
	}, got)
	code, body = stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: collection})
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, mailing.ID.String())

	for _, req := range []matrixRequest{
		{method: http.MethodPost, path: collection, body: map[string]any{}},
		{method: http.MethodPatch, path: item, body: map[string]any{}},
		{method: http.MethodDelete, path: item},
	} {
		code, body := stack.do(t, mxAdmin, req)
		assert.Equal(t, http.StatusNotFound, code, "%s %s is not mounted: %s", req.method, req.path, body)
	}
}

func TestChallengeMailingStatus_SaysWhetherMailsLeaveAndHowOften_AdminOnly(t *testing.T) {
	stack := subscriberStack(t)
	path := "/api/v1/challenges/mailing-status"

	code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: path})
	require.Equal(t, http.StatusOK, code, body)
	assert.JSONEq(t, `{"links_enabled":true,"interval_minutes":1}`, body)

	t.Setenv("CHALLENGE_LINK_KEY", "")
	code, body = stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: path})
	require.Equal(t, http.StatusOK, code, body)
	assert.JSONEq(t, `{"links_enabled":false,"interval_minutes":1}`, body)

	code, body = stack.do(t, mxLearner, matrixRequest{method: http.MethodGet, path: path})
	assert.Equal(t, http.StatusForbidden, code, body)
}

func challengeIDOf(t *testing.T, db *gorm.DB, number int) string {
	t.Helper()
	var challenge scenarioModels.Challenge
	require.NoError(t, db.Where("number = ?", number).First(&challenge).Error)
	return challenge.ID.String()
}

// The preview is the weekly mail itself, rendered for nobody: its personal
// links carry a visible placeholder. It works before CHALLENGE_LINK_KEY is set.
func TestChallengeWeeklyMailPreview_RendersTheWeeklyMail_AdminOnly(t *testing.T) {
	stack := subscriberStack(t)
	t.Setenv("CHALLENGE_LINK_KEY", "")
	seedChallenge(t, stack.db, 3, scenarioModels.ScenarioMachineLocal, time.Now().Add(72*time.Hour))
	path := "/api/v1/challenges/" + challengeIDOf(t, stack.db, 3) + "/weekly-mail-preview"

	for lang, subject := range map[string]string{"fr": "Défi #3\u00a0: Le serveur", "en": "Challenge #3: The server"} {
		code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: path + "?lang=" + lang})
		require.Equal(t, http.StatusOK, code, body)
		var preview struct{ Subject, HTML string }
		require.NoError(t, json.Unmarshal([]byte(body), &preview))
		assert.Equal(t, subject, preview.Subject)
		assert.Contains(t, preview.HTML, "https://www.labinux.com/challenges/3?src=mail")
		assert.Contains(t, preview.HTML, "https://app.example.com/challenges/unsubscribe?t="+scenarioServices.WeeklyMailPreviewToken)
	}

	code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: path + "?lang=de"})
	assert.Equal(t, http.StatusBadRequest, code, body)
	code, body = stack.do(t, mxAdmin, matrixRequest{method: http.MethodGet, path: "/api/v1/challenges/" + uuid.NewString() + "/weekly-mail-preview?lang=fr"})
	assert.Equal(t, http.StatusNotFound, code, body)
	code, body = stack.do(t, mxLearner, matrixRequest{method: http.MethodGet, path: path + "?lang=fr"})
	assert.Equal(t, http.StatusForbidden, code, body)
}
