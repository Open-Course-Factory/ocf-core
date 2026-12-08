package services

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"soli/formations/src/auth/casdoor"
	emailServices "soli/formations/src/email/services"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

var (
	// ErrInvalidSubscription is a malformed address or language.
	ErrInvalidSubscription = errors.New("a valid email and lang fr or en are required")
	// ErrInvalidRunToken is a run token that names no completed challenge run.
	ErrInvalidRunToken = errors.New("the run token does not name a completed challenge run")
	// ErrSubscriberNotFound is a link token no subscriber holds.
	ErrSubscriberNotFound = errors.New("no subscriber for this link")
)

// RunTokenGrace is how long after its expiry a guest token still keeps its
// run's result: the machine is gone, the result screen is not.
const RunTokenGrace = 24 * time.Hour

// UnconfirmedSubscriberRetention is how long an address waits for its
// confirmation before it is deleted.
const UnconfirmedSubscriberRetention = 7 * 24 * time.Hour

// ChallengeWeeklyMailInterval is how often the weekly mail job looks for a
// newly published challenge: each challenge's publish_at is the release
// setting, so its mail leaves within this much of it.
const ChallengeWeeklyMailInterval = time.Minute

// ConfirmationResendCooldown is how long an address waits before a new
// sign-up naming it mails it again.
const ConfirmationResendCooldown = 10 * time.Minute

// ChallengeLinkKeyEnv names the secret the mailed links are derived under, at
// least 32 bytes. Its own, not the guest token key: the guest key must stay
// free to rotate, and rotating this one breaks every link already mailed.
// Without it nobody can sign up and no weekly mail goes out.
const ChallengeLinkKeyEnv = "CHALLENGE_LINK_KEY"

const challengeLinkKeyMinBytes = 32

// ErrChallengeLinksDisabled: CHALLENGE_LINK_KEY is unset or too short.
var ErrChallengeLinksDisabled = errors.New(ChallengeLinkKeyEnv + " is not set or shorter than 32 bytes: the challenges' mailing list is closed")

func challengeLinkKey() []byte {
	if key := os.Getenv(ChallengeLinkKeyEnv); len(key) >= challengeLinkKeyMinBytes {
		return []byte(key)
	}
	return nil
}

// ChallengeLinksEnabled says whether the mailed links can be made.
func ChallengeLinksEnabled() bool {
	return challengeLinkKey() != nil
}

// ChallengeMailer sends one mail as HTML and plain text.
type ChallengeMailer interface {
	SendAlternativeEmail(to, subject, html, text string, headers map[string]string) error
}

// ChallengeSubscriptions is the public challenges' mailing list.
type ChallengeSubscriptions struct {
	db        *gorm.DB
	mailer    ChallengeMailer
	templates emailServices.TemplateService
}

func NewChallengeSubscriptions(db *gorm.DB, mailer ChallengeMailer) *ChallengeSubscriptions {
	return &ChallengeSubscriptions{db: db, mailer: mailer, templates: emailServices.NewTemplateService(db)}
}

// ChallengeSubscriberToken is subscriber's link token: an HMAC of its seed
// under CHALLENGE_LINK_KEY, so the weekly mail can carry it again while the
// database holds only its hash.
func ChallengeSubscriberToken(subscriber *models.ChallengeSubscriber) (string, error) {
	return signWithChallengeLinkKey(subscriber.TokenSeed, sha256.Size)
}

// signWithChallengeLinkKey is the first size bytes of message's HMAC under
// CHALLENGE_LINK_KEY, base64url.
func signWithChallengeLinkKey(message string, size int) (string, error) {
	key := challengeLinkKey()
	if key == nil {
		return "", ErrChallengeLinksDisabled
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(message))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:size]), nil
}

func hashSubscriberToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Subscribe puts email on the list, unconfirmed until its link is followed,
// and mails that link. runToken, when given, is a guest token of a completed
// challenge run whose time the next confirmation keeps.
//
// What it answers never depends on the address being known. A known,
// unconfirmed address gets the confirmation mail again; a confirmed one gets
// nothing, unless runToken asks to keep a time: then a mail asks to confirm
// that, so nobody can add a time to someone else's list.
func (s *ChallengeSubscriptions) Subscribe(email, lang, runToken string) error {
	email, err := normalizeSubscriberEmail(email, lang)
	if err != nil {
		return err
	}
	var pending *models.ScenarioSession
	if runToken != "" {
		if pending, err = s.completedGuestRun(runToken); err != nil {
			return err
		}
	}

	subscriber, mailNeeded, err := s.recordSubscription(email, lang, pending)
	if err != nil || !mailNeeded {
		return err
	}
	// A plain sign-up waits out the cooldown; asking to keep a time needs a
	// run just finished, which nobody can repeat fast.
	if claimed, err := s.claimConfirmationMail(subscriber.ID, time.Now()); err != nil || (!claimed && pending == nil) {
		return err
	}
	s.mailConfirmation(subscriber, pending)
	return nil
}

// claimConfirmationMail records that subscriberID is mailed its confirmation
// now, and says false when it already was within ConfirmationResendCooldown.
// Skipping a mail loses nothing: the link mailed before is the same.
func (s *ChallengeSubscriptions) claimConfirmationMail(subscriberID uuid.UUID, now time.Time) (bool, error) {
	claim := s.db.Model(&models.ChallengeSubscriber{}).
		Where("id = ? AND (confirmation_sent_at IS NULL OR confirmation_sent_at < ?)", subscriberID, now.Add(-ConfirmationResendCooldown)).
		Update("confirmation_sent_at", now)
	return claim.RowsAffected == 1, claim.Error
}

func normalizeSubscriberEmail(email, lang string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || (lang != "fr" && lang != "en") {
		return "", ErrInvalidSubscription
	}
	return email, nil
}

// completedGuestRun is the completed challenge run runToken names, a
// visitor's: an administrator's preview keeps no time.
func (s *ChallengeSubscriptions) completedGuestRun(runToken string) (*models.ScenarioSession, error) {
	runID, guestID, err := casdoor.GuestRunOfToken(runToken, RunTokenGrace)
	if err != nil {
		return nil, ErrInvalidRunToken
	}
	var run models.ScenarioSession
	if err := s.db.Where("id = ? AND user_id = ? AND status = ? AND is_preview = ?", runID, guestID, "completed", false).First(&run).Error; err != nil {
		return nil, ErrInvalidRunToken
	}
	if challenge, _, err := ChallengeOfScenario(s.db, run.ScenarioID); err != nil || challenge == nil {
		return nil, ErrInvalidRunToken
	}
	return &run, nil
}

// recordSubscription creates or updates email's row, and says whether a
// confirmation mail is due.
func (s *ChallengeSubscriptions) recordSubscription(email, lang string, pending *models.ScenarioSession) (*models.ChallengeSubscriber, bool, error) {
	var pendingID *uuid.UUID
	if pending != nil {
		pendingID = &pending.ID
	}
	var subscriber models.ChallengeSubscriber
	err := s.db.Where("email = ?", email).First(&subscriber).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		created, err := s.createSubscriber(email, lang, pendingID)
		return created, err == nil, err
	}
	if err != nil {
		return nil, false, err
	}
	if subscriber.ConfirmedAt != nil && pendingID == nil {
		return &subscriber, false, nil
	}
	updates := map[string]any{}
	if subscriber.ConfirmedAt == nil {
		updates["lang"], subscriber.Lang = lang, lang
	}
	if pendingID != nil {
		updates["pending_session_id"], subscriber.PendingSessionID = pendingID, pendingID
	}
	if len(updates) > 0 {
		if err := s.db.Model(&subscriber).Updates(updates).Error; err != nil {
			return nil, false, err
		}
	}
	return &subscriber, true, nil
}

// createSubscriber starts the address after the challenges already out: the
// first weekly mail is the next one.
func (s *ChallengeSubscriptions) createSubscriber(email, lang string, pendingID *uuid.UUID) (*models.ChallengeSubscriber, error) {
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	subscriber := models.ChallengeSubscriber{
		ID: uuid.New(), Email: email, Lang: lang, TokenSeed: hex.EncodeToString(seed), PendingSessionID: pendingID,
	}
	token, err := ChallengeSubscriberToken(&subscriber)
	if err != nil {
		return nil, err
	}
	subscriber.TokenHash = hashSubscriberToken(token)
	if newest, ok, err := newestPublishedChallenge(s.db, time.Now()); err != nil {
		return nil, err
	} else if ok {
		subscriber.LastSentNumber = newest.Number
	}
	return &subscriber, s.db.Create(&subscriber).Error
}

// mailConfirmation sends the confirmation link. Best effort: the answer never
// says whether a mail went out.
func (s *ChallengeSubscriptions) mailConfirmation(subscriber *models.ChallengeSubscriber, pending *models.ScenarioSession) {
	keptNumber := 0
	if pending != nil {
		if challenge, _, err := ChallengeOfScenario(s.db, pending.ScenarioID); err == nil && challenge != nil {
			keptNumber = challenge.Number
		}
	}
	token, err := ChallengeSubscriberToken(subscriber)
	if err == nil {
		var message challengeMail
		if message, err = confirmMail(s.templates, subscriber, token, keptNumber, readChallengeLinks()); err == nil {
			err = s.mailer.SendAlternativeEmail(subscriber.Email, message.subject, message.html, message.text, message.headers)
		}
	}
	if err != nil {
		slog.Error("could not mail a challenge subscription's confirmation", "subscriber_id", subscriber.ID, "err", err)
	}
}

// subscriberOfToken is the subscriber a link token names.
func subscriberOfToken(db *gorm.DB, token string) (*models.ChallengeSubscriber, error) {
	var subscriber models.ChallengeSubscriber
	err := db.Where("token_hash = ?", hashSubscriberToken(token)).First(&subscriber).Error
	if token == "" || errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSubscriberNotFound
	}
	return &subscriber, err
}

// Confirm confirms the address the token names, and keeps the time of the run
// waiting on it. It returns the address masked, and the number of the
// challenge whose time it kept, or nil.
func (s *ChallengeSubscriptions) Confirm(token string) (*dto.ChallengeSubscriberConfirmOutput, error) {
	subscriber, err := subscriberOfToken(s.db, token)
	if err != nil {
		return nil, err
	}
	out := &dto.ChallengeSubscriberConfirmOutput{Email: maskEmail(subscriber.Email)}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{"pending_session_id": nil}
		if subscriber.ConfirmedAt == nil {
			updates["confirmed_at"] = time.Now()
		}
		if subscriber.PendingSessionID != nil {
			number, kept, err := keepRunResult(tx, subscriber.ID, *subscriber.PendingSessionID)
			if err != nil {
				return err
			}
			if kept {
				out.ResultKept = &dto.ChallengeResultKept{Number: number}
			}
		}
		return tx.Model(subscriber).Updates(updates).Error
	})
	return out, err
}

// keepRunResult copies a run's result to subscriberID's results, replacing
// the one kept for the same level of the same challenge. A run purged
// meanwhile keeps nothing.
func keepRunResult(tx *gorm.DB, subscriberID, runID uuid.UUID) (number int, kept bool, err error) {
	var run models.ScenarioSession
	if err := tx.Where("id = ? AND status = ?", runID, "completed").First(&run).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	} else if err != nil {
		return 0, false, err
	}
	challenge, level, err := ChallengeOfScenario(tx, run.ScenarioID)
	if err != nil || challenge == nil {
		return 0, false, nil
	}
	number = challenge.Number
	duration, plausible := ChallengeTiming(tx, &run)
	completedAt := time.Now()
	if run.CompletedAt != nil {
		completedAt = *run.CompletedAt
	}
	if err := tx.Where("subscriber_id = ? AND number = ? AND level = ?", subscriberID, number, level).Delete(&models.ChallengeSubscriberResult{}).Error; err != nil {
		return 0, false, err
	}
	result := models.ChallengeSubscriberResult{
		ID: uuid.New(), SubscriberID: subscriberID, Number: number, Level: level, DurationSeconds: duration,
		HintsUsed: HintsUsed(tx, run.ID), Plausible: plausible, CompletedAt: completedAt,
	}
	return number, true, tx.Create(&result).Error
}

// maskEmail shows the first letter and the domain: t***@example.com.
func maskEmail(email string) string {
	local, domain, _ := strings.Cut(email, "@")
	if local == "" {
		return "***@" + domain
	}
	return local[:1] + "***@" + domain
}

// Unsubscribe deletes the subscriber the token names, and every result they kept.
func (s *ChallengeSubscriptions) Unsubscribe(token string) error {
	subscriber, err := subscriberOfToken(s.db, token)
	if err != nil {
		return err
	}
	return deleteSubscribers(s.db, []uuid.UUID{subscriber.ID})
}

func deleteSubscribers(db *gorm.DB, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("subscriber_id IN ?", ids).Delete(&models.ChallengeSubscriberResult{}).Error; err != nil {
			return err
		}
		return tx.Where("id IN ?", ids).Delete(&models.ChallengeSubscriber{}).Error
	})
}

// Results are the times the token's subscriber kept, newest first.
func (s *ChallengeSubscriptions) Results(token string) (*dto.ChallengeSubscriberResultsOutput, error) {
	subscriber, err := subscriberOfToken(s.db, token)
	if err != nil {
		return nil, err
	}
	var rows []dto.ChallengeSubscriberResultOutput
	if err := s.db.Model(&models.ChallengeSubscriberResult{}).
		Select("challenge_subscriber_results.number, challenge_subscriber_results.level, challenges.title_fr, challenges.title_en, challenge_subscriber_results.duration_seconds, "+
			"challenge_subscriber_results.hints_used, challenge_subscriber_results.plausible, challenge_subscriber_results.completed_at").
		Joins("LEFT JOIN challenges ON challenges.number = challenge_subscriber_results.number AND challenges.deleted_at IS NULL").
		Where("challenge_subscriber_results.subscriber_id = ?", subscriber.ID).
		Order("challenge_subscriber_results.completed_at DESC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []dto.ChallengeSubscriberResultOutput{}
	}
	return &dto.ChallengeSubscriberResultsOutput{Results: rows}, nil
}

// newestPublishedChallenge is the highest-numbered challenge published by now.
func newestPublishedChallenge(db *gorm.DB, now time.Time) (*models.Challenge, bool, error) {
	var challenge models.Challenge
	err := db.Scopes(PublishedChallenges(now)).Order("number DESC").First(&challenge).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	return &challenge, err == nil, err
}

// SendWeekly mails the newest published challenge to every confirmed
// subscriber not yet told about it, once: only the newest, so an address back
// from a pause gets one mail and not the backlog.
//
// Each address is claimed by moving its LastSentNumber before the mail goes,
// so that two replicas running the job send it once. A mail that fails gives
// the claim back, for a run WeeklyMailRetryDelay later to try again, until
// WeeklyMailMaxAttempts: then the address is given up on for this challenge.
func (s *ChallengeSubscriptions) SendWeekly(now time.Time) error {
	if !ChallengeLinksEnabled() {
		return ErrChallengeLinksDisabled
	}
	challenge, ok, err := newestPublishedChallenge(s.db, now)
	if err != nil || !ok {
		return err
	}
	var due []models.ChallengeSubscriber
	if err := s.db.Where("confirmed_at IS NOT NULL AND last_sent_number < ?", challenge.Number).Find(&due).Error; err != nil {
		return err
	}
	links := readChallengeLinks()
	outcomes := map[weeklySendOutcome]int{}
	for i := range due {
		outcomes[s.sendWeeklyTo(&due[i], challenge, links, now)]++
	}
	return recordChallengeMailing(s.db, challenge.Number, outcomes[weeklyMailSent], outcomes[weeklyMailGivenUp], now)
}

// A weekly mail that fails is tried again WeeklyMailRetryDelay later at the
// earliest, WeeklyMailMaxAttempts times in all: enough for an SMTP outage,
// and an address that always bounces is not hit every minute.
const (
	WeeklyMailMaxAttempts = 3
	WeeklyMailRetryDelay  = 10 * time.Minute
)

// weeklySendOutcome is what became of one address's weekly mail.
type weeklySendOutcome int

const (
	// weeklyMailNotTried: the last failure is too recent, another run had
	// claimed the address, or the claim could not be written; nothing was sent.
	weeklyMailNotTried weeklySendOutcome = iota
	weeklyMailSent
	// weeklyMailRetrying: the send failed, and will be tried again.
	weeklyMailRetrying
	// weeklyMailGivenUp: the last attempt failed; the address is marked as
	// told of this challenge, so that the next one still goes out to it.
	weeklyMailGivenUp
)

func (s *ChallengeSubscriptions) sendWeeklyTo(subscriber *models.ChallengeSubscriber, challenge *models.Challenge, links challengeLinks, now time.Time) weeklySendOutcome {
	failures := failedAttemptsOn(subscriber, challenge)
	if failures > 0 && now.Sub(*subscriber.WeeklyLastFailedAt) < WeeklyMailRetryDelay {
		return weeklyMailNotTried
	}
	// The claim clears the failures: a send that succeeds, or the last one
	// given up on, leaves none for the next challenge.
	claim := s.db.Model(&models.ChallengeSubscriber{}).
		Where("id = ? AND last_sent_number = ?", subscriber.ID, subscriber.LastSentNumber).
		Updates(map[string]any{"last_sent_number": challenge.Number, "weekly_failed_attempts": 0, "weekly_last_failed_at": nil})
	if claim.Error != nil || claim.RowsAffected == 0 {
		return weeklyMailNotTried
	}
	if err := s.mailWeekly(subscriber, challenge, links); err != nil {
		slog.Error("could not mail the challenge of the week", "subscriber_id", subscriber.ID, "number", challenge.Number, "attempt", failures+1, "err", err)
		return s.recordWeeklyFailure(subscriber, challenge.Number, failures+1, now)
	}
	return weeklyMailSent
}

// failedAttemptsOn is how many times challenge's mail already failed to subscriber.
func failedAttemptsOn(subscriber *models.ChallengeSubscriber, challenge *models.Challenge) int {
	if subscriber.WeeklyLastFailedAt == nil || subscriber.WeeklyLastFailedAt.Before(challenge.PublishAt) {
		return 0
	}
	return subscriber.WeeklyFailedAttempts
}

// recordWeeklyFailure gives the claim back with the failure counted, for a
// later run to try again; after the last attempt it keeps the claim.
func (s *ChallengeSubscriptions) recordWeeklyFailure(subscriber *models.ChallengeSubscriber, number, failures int, now time.Time) weeklySendOutcome {
	if failures >= WeeklyMailMaxAttempts {
		return weeklyMailGivenUp
	}
	s.db.Model(&models.ChallengeSubscriber{}).Where("id = ? AND last_sent_number = ?", subscriber.ID, number).
		Updates(map[string]any{"last_sent_number": subscriber.LastSentNumber, "weekly_failed_attempts": failures, "weekly_last_failed_at": now})
	return weeklyMailRetrying
}

// recordChallengeMailing adds a run's counts to the challenge's mailing row:
// the addresses mailed, and the ones given up on. It creates the row on the
// first run that counts any; a run that counts none writes nothing.
func recordChallengeMailing(db *gorm.DB, number, sent, failed int, now time.Time) error {
	if sent+failed == 0 {
		return nil
	}
	mailing := models.ChallengeMailing{ID: uuid.New(), Number: number, StartedAt: now, LastSentAt: now, Recipients: sent, Failed: failed}
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "number"}},
		DoUpdates: clause.Assignments(map[string]any{
			"recipients":   gorm.Expr("challenge_mailings.recipients + ?", sent),
			"failed":       gorm.Expr("challenge_mailings.failed + ?", failed),
			"last_sent_at": now,
		}),
	}).Create(&mailing).Error
}

func (s *ChallengeSubscriptions) mailWeekly(subscriber *models.ChallengeSubscriber, challenge *models.Challenge, links challengeLinks) error {
	token, err := ChallengeSubscriberToken(subscriber)
	if err != nil {
		return err
	}
	var last *models.ChallengeSubscriberResult
	var previous models.ChallengeSubscriberResult
	// The discovery time only: the line speaks of one time, and every player has one.
	if err := s.db.Where("subscriber_id = ? AND number = ? AND level = ?", subscriber.ID, challenge.Number-1, models.ChallengeLevelDiscovery).
		First(&previous).Error; err == nil {
		last = &previous
	}
	message, err := weeklyMail(s.templates, subscriber, token, challenge, last, links)
	if err != nil {
		return err
	}
	return s.mailer.SendAlternativeEmail(subscriber.Email, message.subject, message.html, message.text, message.headers)
}

// ErrUnknownMailLang is a mail language other than fr or en.
var ErrUnknownMailLang = errors.New("lang must be fr or en")

// WeeklyMailPreview is the weekly mail of challengeID as a subscriber in lang
// would get it, its personal links carrying WeeklyMailPreviewToken. It needs
// no CHALLENGE_LINK_KEY. gorm.ErrRecordNotFound for an unknown challenge.
func (s *ChallengeSubscriptions) WeeklyMailPreview(challengeID uuid.UUID, lang string) (subject, html string, err error) {
	message, err := s.renderWeeklyMailPreview(challengeID, lang)
	return message.subject, message.html, err
}

// MailWeeklyMailPreview sends the WeeklyMailPreview to the address to: an
// administrator's test, recorded nowhere.
func (s *ChallengeSubscriptions) MailWeeklyMailPreview(challengeID uuid.UUID, lang, to string) error {
	message, err := s.renderWeeklyMailPreview(challengeID, lang)
	if err != nil {
		return err
	}
	return s.mailer.SendAlternativeEmail(to, message.subject, message.html, message.text, nil)
}

func (s *ChallengeSubscriptions) renderWeeklyMailPreview(challengeID uuid.UUID, lang string) (challengeMail, error) {
	if _, known := challengeMailCopies[lang]; !known {
		return challengeMail{}, ErrUnknownMailLang
	}
	var challenge models.Challenge
	if err := s.db.Omit("card_background").First(&challenge, "id = ?", challengeID).Error; err != nil {
		return challengeMail{}, err
	}
	nobody := models.ChallengeSubscriber{Lang: lang}
	return weeklyMail(s.templates, &nobody, WeeklyMailPreviewToken, &challenge, nil, readChallengeLinks())
}

// PurgeUnconfirmedChallengeSubscribers deletes the addresses created before
// cutoff and never confirmed: without the confirmation there is no consent.
func PurgeUnconfirmedChallengeSubscribers(db *gorm.DB, cutoff time.Time) error {
	var ids []uuid.UUID
	if err := db.Model(&models.ChallengeSubscriber{}).Where("confirmed_at IS NULL AND created_at < ?", cutoff).Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("list unconfirmed challenge subscribers: %w", err)
	}
	return deleteSubscribers(db, ids)
}
