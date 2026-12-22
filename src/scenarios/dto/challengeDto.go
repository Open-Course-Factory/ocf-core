package dto

import (
	"time"

	"github.com/google/uuid"
)

type CreateChallengeInput struct {
	Number           int       `json:"number" mapstructure:"number"`
	ScenarioID       uuid.UUID `json:"scenario_id" mapstructure:"scenario_id"`
	PublishAt        time.Time `json:"publish_at" mapstructure:"publish_at"`
	TitleFr          string    `json:"title_fr" mapstructure:"title_fr"`
	TitleEn          string    `json:"title_en" mapstructure:"title_en"`
	HookFr           string    `json:"hook_fr" mapstructure:"hook_fr"`
	HookEn           string    `json:"hook_en" mapstructure:"hook_en"`
	EstimatedMinutes int       `json:"estimated_minutes" mapstructure:"estimated_minutes"`
	OgImageURL       string    `json:"og_image_url" mapstructure:"og_image_url"`
	MinStepSeconds   int       `json:"min_step_seconds" mapstructure:"min_step_seconds"`
	// ExpertScenarioID is the expert level's lab, null for a challenge with
	// the discovery level only.
	ExpertScenarioID       *uuid.UUID `json:"expert_scenario_id" mapstructure:"expert_scenario_id"`
	ExpertEstimatedMinutes int        `json:"expert_estimated_minutes" mapstructure:"expert_estimated_minutes"`
}

type EditChallengeInput struct {
	Number           *int       `json:"number,omitempty" mapstructure:"number"`
	ScenarioID       *uuid.UUID `json:"scenario_id,omitempty" mapstructure:"scenario_id"`
	PublishAt        *time.Time `json:"publish_at,omitempty" mapstructure:"publish_at"`
	TitleFr          *string    `json:"title_fr,omitempty" mapstructure:"title_fr"`
	TitleEn          *string    `json:"title_en,omitempty" mapstructure:"title_en"`
	HookFr           *string    `json:"hook_fr,omitempty" mapstructure:"hook_fr"`
	HookEn           *string    `json:"hook_en,omitempty" mapstructure:"hook_en"`
	EstimatedMinutes *int       `json:"estimated_minutes,omitempty" mapstructure:"estimated_minutes"`
	OgImageURL       *string    `json:"og_image_url,omitempty" mapstructure:"og_image_url"`
	MinStepSeconds   *int       `json:"min_step_seconds,omitempty" mapstructure:"min_step_seconds"`
	// ExpertScenarioID: the nil UUID takes the expert level away.
	ExpertScenarioID       *uuid.UUID `json:"expert_scenario_id,omitempty" mapstructure:"expert_scenario_id"`
	ExpertEstimatedMinutes *int       `json:"expert_estimated_minutes,omitempty" mapstructure:"expert_estimated_minutes"`
}

// ChallengeOutput is the administrators' view of a challenge.
type ChallengeOutput struct {
	ID uuid.UUID `json:"id"`
	CreateChallengeInput
	// HasCardBackground: a theme picture is stored for the cards
	// (PUT /challenges/:id/background).
	HasCardBackground bool      `json:"has_card_background"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// PublicChallengeOutput is what anyone may read of a published challenge.
type PublicChallengeOutput struct {
	Number           int       `json:"number"`
	TitleFr          string    `json:"title_fr"`
	TitleEn          string    `json:"title_en"`
	HookFr           string    `json:"hook_fr"`
	HookEn           string    `json:"hook_en"`
	EstimatedMinutes int       `json:"estimated_minutes"`
	OgImageURL       string    `json:"og_image_url"`
	PublishAt        time.Time `json:"publish_at"`
	// StepCount and EstimatedMinutes are the discovery level's, as Levels[0].
	StepCount int `json:"step_count"`
	// Levels is discovery, then expert when the challenge has one.
	Levels []ChallengeLevelOutput `json:"levels"`
	// SolvedCount is how many runs were finished, both levels and replays
	// included. Only the list carries it, and none is the same as zero.
	SolvedCount int64 `json:"solved_count,omitempty"`
	// SharedResult is the result a shared link (?r=) carries, once its
	// signature is checked: the time to beat on the page it opens.
	SharedResult *SharedChallengeResult `json:"shared_result,omitempty"`
}

// ChallengeLevelOutput is one level of a challenge: discovery or expert.
type ChallengeLevelOutput struct {
	Level            string `json:"level"`
	StepCount        int    `json:"step_count"`
	EstimatedMinutes int    `json:"estimated_minutes"`
	// MachineCount and MemoryMiB are what a run of the level starts in the
	// visitor's browser: its machines and their memory together, for the page
	// to refuse a computer too small before the start takes guest machines.
	MachineCount int `json:"machine_count"`
	MemoryMiB    int `json:"memory_mib"`
}

// SharedChallengeResult is a run's time, hint penalty included, hints, and
// the level it was run at: discovery or expert.
type SharedChallengeResult struct {
	Seconds int    `json:"seconds"`
	Hints   int    `json:"hints"`
	Level   string `json:"level"`
}

type PublicChallengeListOutput struct {
	Challenges    []PublicChallengeOutput `json:"challenges"`
	NextPublishAt *time.Time              `json:"next_publish_at"`
}

// GuestAvailabilityOutput: State is open, busy, full or closed.
type GuestAvailabilityOutput struct {
	State      string `json:"state"`
	Free       int    `json:"free"`
	Cap        int    `json:"cap"`
	RetryAfter int    `json:"retry_after"`
}

type GuestStartOutput struct {
	SessionID string    `json:"session_id"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ChallengeEventInput is an event a challenge's page reports; the allowed
// values are services.IsBrowserChallengeEvent's.
type ChallengeEventInput struct {
	Event  string `json:"event"`
	Detail string `json:"detail"`
	Device string `json:"device"`
}

// GuestStartInput is the optional body of a guest start: the visitor's device
// class, counted with the start (missing or unknown counts as "unknown"), the
// language the page is shown in, which the run takes when the challenge
// offers it, and the level to run: discovery (the default) or expert.
type GuestStartInput struct {
	Device string `json:"device"`
	Locale string `json:"locale"`
	Level  string `json:"level" enums:"discovery,expert"`
}

// CreateChallengeEventInput is one count, written by the server only: the
// generic ChallengeEvent routes are read-only.
type CreateChallengeEventInput struct {
	ChallengeNumber int    `json:"challenge_number" mapstructure:"challenge_number"`
	Event           string `json:"event" mapstructure:"event"`
	Detail          string `json:"detail" mapstructure:"detail"`
	Device          string `json:"device" mapstructure:"device"`
	Level           string `json:"level" mapstructure:"level"`
}

// EditChallengeEventInput is empty: a count is never edited.
type EditChallengeEventInput struct{}

type ChallengeEventOutput struct {
	ID uuid.UUID `json:"id"`
	CreateChallengeEventInput
	CreatedAt time.Time `json:"created_at"`
}

// ChallengeStatsOutput is every challenge's anonymous counts, newest number
// first. Counts at zero are left out; readers fill the gaps.
type ChallengeStatsOutput struct {
	Challenges []ChallengeStats `json:"challenges"`
}

type ChallengeStats struct {
	Number        int                     `json:"number"`
	TitleFr       string                  `json:"title_fr"`
	TitleEn       string                  `json:"title_en"`
	PublishAt     time.Time               `json:"publish_at"`
	ByDevice      []ChallengeDeviceFunnel `json:"by_device"`
	ViewsBySource []ChallengeSourceCount  `json:"views_by_source"`
	Refusals      []ChallengeReasonCount  `json:"refusals"`
	Shares        []ChallengeChannelCount `json:"shares"`
	TrainerCTA    int64                   `json:"trainer_cta"`
	// ByLevel counts the runs per level, discovery then expert. Counts from
	// before the levels carry none and are in ByDevice only.
	ByLevel []ChallengeLevelFunnel `json:"by_level"`
}

type ChallengeLevelFunnel struct {
	Level  string `json:"level"`
	Start  int64  `json:"start"`
	Ready  int64  `json:"ready"`
	Finish int64  `json:"finish"`
}

type ChallengeDeviceFunnel struct {
	Device  string `json:"device"`
	View    int64  `json:"view"`
	Refused int64  `json:"refused"`
	Start   int64  `json:"start"`
	Full    int64  `json:"full"`
	Ready   int64  `json:"ready"`
	Finish  int64  `json:"finish"`
}

type ChallengeSourceCount struct {
	Source string `json:"source"`
	Count  int64  `json:"count"`
}

type ChallengeReasonCount struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

type ChallengeChannelCount struct {
	Channel string `json:"channel"`
	Count   int64  `json:"count"`
}

// ChallengeSubscribeInput signs an address up to the public challenges'
// mailing list. RunToken is the guest token of a completed run, to keep its time.
type ChallengeSubscribeInput struct {
	Email    string `json:"email"`
	Lang     string `json:"lang"`
	RunToken string `json:"run_token,omitempty"`
}

// ChallengeSubscriberTokenInput carries a subscriber's link token.
type ChallengeSubscriberTokenInput struct {
	Token string `json:"token"`
}

// ChallengeSubscribeOutput is the same for every address: "pending".
type ChallengeSubscribeOutput struct {
	Status string `json:"status"`
}

// ChallengeSubscriberConfirmOutput: Email is masked; ResultKept names the
// challenge whose time this confirmation kept, null when none.
type ChallengeSubscriberConfirmOutput struct {
	Email      string               `json:"email"`
	ResultKept *ChallengeResultKept `json:"result_kept"`
}

type ChallengeResultKept struct {
	Number int `json:"number"`
}

type ChallengeSubscriberResultOutput struct {
	Number int `json:"number"`
	// Level is discovery or expert: a subscriber keeps one time per level.
	Level           string    `json:"level"`
	TitleFr         string    `json:"title_fr"`
	TitleEn         string    `json:"title_en"`
	DurationSeconds *int      `json:"duration_seconds"`
	HintsUsed       int       `json:"hints_used"`
	Plausible       *bool     `json:"plausible"`
	CompletedAt     time.Time `json:"completed_at"`
}

type ChallengeSubscriberResultsOutput struct {
	Results []ChallengeSubscriberResultOutput `json:"results"`
}

// ChallengeSubscriberOutput is an address of the mailing list as administrators
// read it: never its token seed or hash, from which its links derive.
type ChallengeSubscriberOutput struct {
	ID             uuid.UUID  `json:"id"`
	Email          string     `json:"email"`
	Lang           string     `json:"lang"`
	ConfirmedAt    *time.Time `json:"confirmed_at"`
	LastSentNumber int        `json:"last_sent_number"`
	CreatedAt      time.Time  `json:"created_at"`
}

// ChallengeSubscriberKeptResultOutput is a time a subscriber kept, as
// administrators read it.
type ChallengeSubscriberKeptResultOutput struct {
	ID              uuid.UUID `json:"id"`
	SubscriberID    uuid.UUID `json:"subscriber_id"`
	Number          int       `json:"number"`
	Level           string    `json:"level"`
	DurationSeconds *int      `json:"duration_seconds"`
	HintsUsed       int       `json:"hints_used"`
	Plausible       *bool     `json:"plausible"`
	CompletedAt     time.Time `json:"completed_at"`
}

// ChallengeMailingStatusOutput says whether the weekly mails can leave, and
// how often the job looks for a newly published challenge.
type ChallengeMailingStatusOutput struct {
	LinksEnabled    bool `json:"links_enabled"`
	IntervalMinutes int  `json:"interval_minutes"`
}

// ChallengeMailPreviewOutput is a rendered mail, for an administrator to look at.
type ChallengeMailPreviewOutput struct {
	Subject string `json:"subject"`
	HTML    string `json:"html"`
}

// ChallengeMailTestInput is the language of a test weekly mail.
type ChallengeMailTestInput struct {
	Lang string `json:"lang"`
}

// ChallengeMailTestOutput says where the test mail went: the caller's own address.
type ChallengeMailTestOutput struct {
	SentTo string `json:"sent_to"`
}

// ChallengeMailingOutput is a challenge's weekly mail as administrators read it.
type ChallengeMailingOutput struct {
	ID         uuid.UUID `json:"id"`
	Number     int       `json:"number"`
	StartedAt  time.Time `json:"started_at"`
	LastSentAt time.Time `json:"last_sent_at"`
	Recipients int       `json:"recipients"`
	Failed     int       `json:"failed"`
}

// NoChallengeSubscriberInput: the mailing list is written only by its public
// routes (services.ChallengeSubscriptions), never through the generic ones.
type NoChallengeSubscriberInput struct{}
