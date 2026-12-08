package services

import (
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"time"

	"soli/formations/src/auth/casdoor"
	configRepositories "soli/formations/src/configuration/repositories"
	"soli/formations/src/scenarios/models"
	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// GuestChallengesFeatureKey opens the public challenges to visitors without an
// account. Declared disabled, so a platform stays closed until an
// administrator opens it.
const GuestChallengesFeatureKey = "guest_challenges"

// GuestChallengeSettings is the feature row's JSON Value.
type GuestChallengeSettings struct {
	// Cap is how many guest machines may run at once.
	Cap int `json:"cap"`
	// BusyRatio of Cap in use reads as busy.
	BusyRatio float64 `json:"busy_ratio"`
	// TTLMinutes is a guest run's life.
	TTLMinutes int `json:"ttl_minutes"`
	// PerIPPer10Min is how many runs one address may start in 10 minutes.
	PerIPPer10Min int `json:"per_ip_per_10min"`
	// SubscribesPerIPPer10Min is how many mailing-list sign-ups one address
	// may send in 10 minutes: each one can mail somebody.
	SubscribesPerIPPer10Min int `json:"subscribes_per_ip_per_10min"`
}

// DefaultGuestChallengeSettings is what a key left out of the row takes. A
// guest machine runs in the visitor's browser and costs the server little, so
// the cap is wide; the TTL leaves a slow beginner twice a challenge's usual
// 15 to 20 minutes; 30 starts per address lets a class behind one NAT play.
var DefaultGuestChallengeSettings = GuestChallengeSettings{Cap: 200, BusyRatio: 0.8, TTLMinutes: 40, PerIPPer10Min: 30, SubscribesPerIPPer10Min: 5}

// DefaultGuestChallengeSettingsJSON seeds the feature row.
func DefaultGuestChallengeSettingsJSON() string {
	raw, _ := json.Marshal(DefaultGuestChallengeSettings)
	return string(raw)
}

// ReadGuestChallenges says whether guests may start challenges, and with
// which settings. Closed too when ocf-core cannot sign their tokens.
func ReadGuestChallenges(db *gorm.DB) (open bool, settings GuestChallengeSettings) {
	settings = DefaultGuestChallengeSettings
	feature, err := configRepositories.NewFeatureRepository(db).GetFeatureByKey(GuestChallengesFeatureKey)
	if err != nil {
		return false, settings
	}
	if feature.Value != "" {
		if err := json.Unmarshal([]byte(feature.Value), &settings); err != nil {
			slog.Warn("guest challenge settings unreadable: using the defaults", "err", err)
			settings = DefaultGuestChallengeSettings
		}
	}
	return feature.Enabled && casdoor.GuestTokensEnabled(), settings
}

// ErrChallengeScenarioNotPublic and ErrChallengeScenarioTrusted refuse a
// scenario no visitor may run: one outside the public catalogue, and one whose
// checks a learner who owns the machine could fake (an exam, crash traps).
var (
	ErrChallengeScenarioNotPublic = errors.New("a challenge needs a public lab that belongs to no organization")
	ErrChallengeScenarioTrusted   = errors.New("a challenge cannot run an exam or a crash-trap lab")
)

// ChallengeScenarioProblem says why scenario cannot be a challenge's, nil when it can.
func ChallengeScenarioProblem(db *gorm.DB, scenario *models.Scenario) error {
	if !scenario.IsPublic || scenario.OrganizationID != nil {
		return ErrChallengeScenarioNotPublic
	}
	if scenario.CrashTraps {
		return ErrChallengeScenarioTrusted
	}
	exams, err := ExamScenarios(db, []uuid.UUID{scenario.ID})
	if err != nil {
		return err
	}
	if exams[scenario.ID] {
		return ErrChallengeScenarioTrusted
	}
	return nil
}

// HintPenaltySeconds is what each hint level of a challenge's step adds to
// the run's time: a little help, a big help, then the solution. A deeper
// level costs as much as the solution.
var HintPenaltySeconds = []int{15, 30, 60}

// hintPenalty is what revealing a step's first `revealed` hints costs.
func hintPenalty(revealed int) int {
	total := 0
	for level := range revealed {
		total += HintPenaltySeconds[min(level, len(HintPenaltySeconds)-1)]
	}
	return total
}

// ChallengeOfScenario is the challenge one of whose levels runs scenarioID,
// and that level: the one place that finds a run's challenge. Nil and "" when
// the scenario is no challenge's; the newest number when several share it.
func ChallengeOfScenario(db *gorm.DB, scenarioID uuid.UUID) (*models.Challenge, string, error) {
	var challenges []models.Challenge
	if err := db.Where("scenario_id = ? OR expert_scenario_id = ?", scenarioID, scenarioID).
		Order("number DESC").Limit(1).Find(&challenges).Error; err != nil || len(challenges) == 0 {
		return nil, "", err
	}
	return &challenges[0], challenges[0].LevelOf(scenarioID), nil
}

// runChallenge is the challenge of session's lab, nil for any other lab or
// when it cannot be read.
func runChallenge(db *gorm.DB, session *models.ScenarioSession) *models.Challenge {
	challenge, _, err := ChallengeOfScenario(db, session.ScenarioID)
	if err != nil {
		slog.Warn("could not read the challenge of a run", "session_id", session.ID, "err", err)
	}
	return challenge
}

// ChallengePenaltySeconds is what the hints a run revealed add to its time
// when its lab is a challenge's: zero for any other lab. It counts while the
// run goes on, so the challenge's clock can show it.
func ChallengePenaltySeconds(db *gorm.DB, session *models.ScenarioSession) int {
	if runChallenge(db, session) == nil {
		return 0
	}
	return revealedHintsPenalty(db, session.ID)
}

func revealedHintsPenalty(db *gorm.DB, sessionID uuid.UUID) int {
	var revealed []int
	if err := db.Model(&models.ScenarioStepProgress{}).Where("session_id = ?", sessionID).Pluck("hints_revealed", &revealed).Error; err != nil {
		slog.Warn("could not count a run's hints", "session_id", sessionID, "err", err)
		return 0
	}
	penalty := 0
	for _, hints := range revealed {
		penalty += hintPenalty(hints)
	}
	return penalty
}

// ChallengeTiming is how long a completed run took from ReadyAt, its hints'
// penalty included, and whether it is plausible: no step completed sooner
// than its challenge's MinStepSeconds after the previous mark. The penalty
// stays out of plausibility, which judges how fast the steps really went.
// Both nil until the run is completed with a ReadyAt.
func ChallengeTiming(db *gorm.DB, session *models.ScenarioSession) (durationSeconds *int, plausible *bool) {
	if session.Status != "completed" || session.CompletedAt == nil || session.ReadyAt == nil {
		return nil, nil
	}
	duration := int(session.CompletedAt.Sub(*session.ReadyAt).Seconds())
	minStepSeconds := 0
	if challenge := runChallenge(db, session); challenge != nil {
		duration += revealedHintsPenalty(db, session.ID)
		minStepSeconds = challenge.MinStepSeconds
	}
	var progress []models.ScenarioStepProgress
	if err := db.Where("session_id = ? AND completed_at IS NOT NULL", session.ID).Find(&progress).Error; err != nil {
		slog.Warn("could not read a run's steps", "session_id", session.ID, "err", err)
		return &duration, nil
	}
	ok := stepsPlausible(*session.ReadyAt, progress, time.Duration(minStepSeconds)*time.Second)
	return &duration, &ok
}

// stepsPlausible: each step completed at least min after the previous mark,
// the first one after ready.
func stepsPlausible(ready time.Time, progress []models.ScenarioStepProgress, min time.Duration) bool {
	sort.Slice(progress, func(i, j int) bool { return progress[i].StepOrder < progress[j].StepOrder })
	mark := ready
	for _, step := range progress {
		if step.CompletedAt.Sub(mark) < min {
			return false
		}
		mark = *step.CompletedAt
	}
	return true
}

// HintsUsed is how many hints the run revealed, all steps together.
func HintsUsed(db *gorm.DB, sessionID uuid.UUID) int {
	var used int
	if err := db.Model(&models.ScenarioStepProgress{}).Where("session_id = ?", sessionID).
		Select("COALESCE(SUM(hints_revealed), 0)").Scan(&used).Error; err != nil {
		slog.Warn("could not count a run's hints", "session_id", sessionID, "err", err)
	}
	return used
}

// MarkRunReady records, once, when the learner first opened the console of
// the run on terminalSessionID.
func (s *ScenarioSessionService) MarkRunReady(terminalSessionID string) {
	marked := s.db.Model(&models.ScenarioSession{}).
		Where("terminal_session_id = ? AND ready_at IS NULL", terminalSessionID).
		Update("ready_at", time.Now())
	if marked.Error != nil {
		slog.Error("could not record when a run's console opened", "terminal_session_id", terminalSessionID, "err", marked.Error)
		return
	}
	if marked.RowsAffected == 0 {
		return
	}
	var run models.ScenarioSession
	if err := s.db.Select("challenge_number", "challenge_device", "scenario_id").
		Where("terminal_session_id = ?", terminalSessionID).First(&run).Error; err == nil {
		countGuestChallengeRun(s.db, &run, ChallengeEventReady)
	}
}

// countGuestChallengeRun counts event for a guest's run of a public
// challenge, at the level its lab is, and nothing for any other run.
func countGuestChallengeRun(db *gorm.DB, run *models.ScenarioSession, event string) {
	if run.ChallengeNumber == nil {
		return
	}
	_, level, err := ChallengeOfScenario(db, run.ScenarioID)
	if err != nil {
		slog.Warn("could not read the level of a challenge run", "number", *run.ChallengeNumber, "err", err)
	}
	RecordChallengeEvent(db, *run.ChallengeNumber, event, "", run.ChallengeDevice, level)
}

// GuestRunRetention is how long a guest's runs are kept.
const GuestRunRetention = 30 * 24 * time.Hour

// PurgeGuestRuns deletes the guests' runs started before cutoff, with their
// steps and flags, and the guests' terminals and key rows created before it.
func PurgeGuestRuns(db *gorm.DB, cutoff time.Time) error {
	guests := casdoor.GuestUserIDPrefix + "%"
	return db.Transaction(func(tx *gorm.DB) error {
		runs := tx.Model(&models.ScenarioSession{}).Unscoped().Select("id").
			Where("user_id LIKE ? AND started_at < ?", guests, cutoff)
		for _, model := range []any{&models.ScenarioStepProgress{}, &models.ScenarioFlag{}} {
			if err := tx.Unscoped().Where("session_id IN (?)", runs).Delete(model).Error; err != nil {
				return err
			}
		}
		if err := tx.Unscoped().Where("user_id LIKE ? AND started_at < ?", guests, cutoff).Delete(&models.ScenarioSession{}).Error; err != nil {
			return err
		}
		for _, model := range []any{&terminalModels.Terminal{}, &terminalModels.UserTerminalKey{}} {
			if err := tx.Unscoped().Where("user_id LIKE ? AND created_at < ?", guests, cutoff).Delete(model).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// PublishedChallenges keeps the challenges out by now: the one place that says
// what "published" means, with ChallengePublished its twin for a loaded row.
func PublishedChallenges(now time.Time) func(*gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB { return db.Where("publish_at <= ?", now) }
}

// ScheduledChallenges keeps the challenges not out by now: PublishedChallenges' complement.
func ScheduledChallenges(now time.Time) func(*gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB { return db.Where("publish_at > ?", now) }
}

// ChallengePublished is PublishedChallenges for a challenge already read.
func ChallengePublished(challenge *models.Challenge, now time.Time) bool {
	return !challenge.PublishAt.After(now)
}

// MarkChallengeLabs makes every lab a live challenge runs, at either level, a
// challenge lab: the startup backfill of Scenario.Kind. Idempotent.
func MarkChallengeLabs(db *gorm.DB) error {
	discovery := db.Model(&models.Challenge{}).Select("scenario_id")
	expert := db.Model(&models.Challenge{}).Select("expert_scenario_id").Where("expert_scenario_id IS NOT NULL")
	return db.Model(&models.Scenario{}).
		Where("kind <> ? AND (id IN (?) OR id IN (?))", models.ScenarioKindChallenge, discovery, expert).
		Update("kind", models.ScenarioKindChallenge).Error
}
