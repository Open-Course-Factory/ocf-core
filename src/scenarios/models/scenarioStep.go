package models

import (
	"fmt"
	"log"
	"math"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScenarioStep represents a single step within a scenario
type ScenarioStep struct {
	entityManagementModels.BaseModel
	ScenarioID            uuid.UUID `gorm:"type:uuid;not null;index" json:"scenario_id"`
	Order                 int       `gorm:"not null" json:"order"`
	Title                 string    `gorm:"type:varchar(500);not null" json:"title"`
	StepType              string    `gorm:"type:varchar(50);default:'terminal'" json:"step_type"`
	// Machine names the lab machine the step's scripts run on (a
	// ScenarioMachine of the lab); empty is the main machine.
	Machine string `gorm:"type:varchar(63)" json:"machine,omitempty" mapstructure:"machine"`
	ShowImmediateFeedback bool      `gorm:"default:false" json:"show_immediate_feedback"`
	// QuizScoringMode is how a quiz step turns answers into a score; empty
	// means QuizScoringAllOrNothing. See services.ScoreQuiz.
	QuizScoringMode string `gorm:"type:varchar(32)" json:"quiz_scoring_mode,omitempty" mapstructure:"quiz_scoring_mode"`
	// QuizWrongPenalty is a pointer because GORM skips a zero value on insert
	// when the column has a default: a plain float64 would turn an author's
	// "no penalty" (0) into 1. Read it through WrongPenalty.
	QuizWrongPenalty *float64 `gorm:"default:1" json:"quiz_wrong_penalty,omitempty" mapstructure:"quiz_wrong_penalty"`
	// Ungraded leaves the step out of the grade, as a survey is. Negative so
	// that absent means graded: a "graded" bool with default:true would turn
	// an author's false into true on insert.
	Ungraded bool `gorm:"default:false" json:"ungraded,omitempty" mapstructure:"ungraded"`
	// ShowTerminal opens a quiz or survey step with the console docked beside
	// the questions instead of collapsed to a strip, for a quiz that asks about
	// what the terminal just showed. The learner can still collapse it.
	ShowTerminal bool `gorm:"default:false" json:"show_terminal,omitempty" mapstructure:"show_terminal"`
	TextContent          string    `gorm:"type:text" json:"text_content,omitempty"` // markdown
	HintContent           string    `gorm:"type:text" json:"hint_content,omitempty"` // markdown
	VerifyScript          string    `gorm:"type:text" json:"-"`
	BackgroundScript      string    `gorm:"type:text" json:"-"`
	// ForegroundScript is typed into the learner's own shell at the end of the
	// step's provisioning, matching KillerCoda's semantics: the learner watches
	// it run, and anything it changes about the shell — cd, export, a function —
	// persists for them. That is what distinguishes it from BackgroundScript,
	// which runs in a separate non-interactive exec they never see.
	//
	// Delivery is best-effort. It needs a console attached, so a learner who has
	// not opened their terminal simply misses it; the level itself is already
	// provisioned by the time this runs, so nothing is left unsolvable.
	ForegroundScript string `gorm:"type:text" json:"-"`
	// Intro/outro banners. The trainer picks an effect by name and types a
	// line; the engine turns that into an ocf-banner call in the container, so
	// nobody has to write shell to get one. Empty effect or empty text means no
	// banner — both are required for anything to render.
	//
	// These hold an effect NAME and the TEXT, never a rendered asset: tte draws
	// live inside the container, and a step configured with an effect still
	// runs unchanged on an image that has no tte.
	IntroEffect string `gorm:"type:varchar(64)" json:"intro_effect,omitempty" mapstructure:"intro_effect"`
	IntroText   string `gorm:"type:varchar(500)" json:"intro_text,omitempty" mapstructure:"intro_text"`
	OutroEffect string `gorm:"type:varchar(64)" json:"outro_effect,omitempty" mapstructure:"outro_effect"`
	OutroText   string `gorm:"type:varchar(500)" json:"outro_text,omitempty" mapstructure:"outro_text"`
	// BackgroundTimeoutSeconds overrides the engine's timeout for this step's
	// background script. 0 means "use the engine default", which depends on
	// whether the step is the initial setup or a later one.
	BackgroundTimeoutSeconds int `gorm:"default:0" json:"background_timeout_seconds,omitempty" mapstructure:"background_timeout_seconds"`
	// BackgroundAsync forces this step's provisioning off the advance request
	// and into a background goroutine, moving the session to "provisioning"
	// until it finishes. Long timeouts imply it; this flag opts a step in
	// regardless of its timeout.
	BackgroundAsync    bool                   `gorm:"default:false" json:"background_async,omitempty" mapstructure:"background_async"`
	HasFlag            bool                   `gorm:"default:false" json:"has_flag"`
	FlagPath           string                 `gorm:"type:varchar(500)" json:"flag_path,omitempty"` // where to place the flag file in the container
	FlagLevel          int                    `gorm:"default:0" json:"flag_level"`
	// Deprecated: content lives inline only (InlineFileBackedContent empties
	// these at startup). Kept for rollback safety; drop in the next release.
	VerifyScriptID     *uuid.UUID             `gorm:"type:uuid;index" json:"verify_script_id,omitempty" mapstructure:"verify_script_id"`
	BackgroundScriptID *uuid.UUID             `gorm:"type:uuid;index" json:"background_script_id,omitempty" mapstructure:"background_script_id"`
	ForegroundScriptID *uuid.UUID             `gorm:"type:uuid;index" json:"foreground_script_id,omitempty" mapstructure:"foreground_script_id"`
	TextFileID         *uuid.UUID             `gorm:"type:uuid;index" json:"text_file_id,omitempty" mapstructure:"text_file_id"`
	HintFileID         *uuid.UUID             `gorm:"type:uuid;index" json:"hint_file_id,omitempty" mapstructure:"hint_file_id"`
	Hints              []ScenarioStepHint     `gorm:"foreignKey:StepID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"hints,omitempty"`
	Questions          []ScenarioStepQuestion `gorm:"foreignKey:StepID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"questions,omitempty"`
}

// Implement interfaces for entity management system
func (s ScenarioStep) GetBaseModel() entityManagementModels.BaseModel {
	return s.BaseModel
}

func (s ScenarioStep) GetReferenceObject() string {
	return "ScenarioStep"
}

// TableName specifies the table name
func (ScenarioStep) TableName() string {
	return "scenario_steps"
}

// Canonical step_type values. The strings are part of the stored data and the
// API contract with the frontend, so they must not be renamed.
const (
	StepTypeTerminal = "terminal"
	StepTypeFlag     = "flag"
	StepTypeQuiz     = "quiz"
	// StepTypeSurvey asks questions like a quiz but has no right answers: it
	// is never scored, never graded and never shows a correction.
	StepTypeSurvey = "survey"
)

// StepAsksQuestions reports whether a step of this type is passed by
// answering its questions (quiz or survey) through submit-quiz.
func StepAsksQuestions(stepType string) bool {
	return stepType == StepTypeQuiz || stepType == StepTypeSurvey
}

// CountsTowardGrade reports whether the step weighs in the session's grade:
// a survey never does, and an author can leave any other step out.
func (s ScenarioStep) CountsTowardGrade() bool {
	return s.StepType != StepTypeSurvey && !s.Ungraded
}

// AsksQuestions is StepAsksQuestions for this step's type.
func (s ScenarioStep) AsksQuestions() bool {
	return StepAsksQuestions(s.StepType)
}

// Quiz scoring modes. All-or-nothing counts a question only when answered
// exactly right; partial gives credit per correct tick and takes some back
// per wrong one, so a question may go negative; partial_question_floor is
// partial where a question never goes below 0, so a wrong guess cannot pull
// the grade down.
const (
	QuizScoringAllOrNothing         = "all_or_nothing"
	QuizScoringPartial              = "partial"
	QuizScoringPartialQuestionFloor = "partial_question_floor"

	DefaultQuizWrongPenalty = 1.0
	MaxQuizWrongPenalty     = 10.0
)

// ScoringMode is the step's quiz scoring mode, empty resolved to the default.
func (s ScenarioStep) ScoringMode() string {
	if s.QuizScoringMode == "" {
		return QuizScoringAllOrNothing
	}
	return s.QuizScoringMode
}

// IsPartialScoring is true for both partial modes: they share per-tick credit
// and the penalty, and differ only in flooring each question at 0.
func (s ScenarioStep) IsPartialScoring() bool {
	mode := s.ScoringMode()
	return mode == QuizScoringPartial || mode == QuizScoringPartialQuestionFloor
}

// WrongPenalty is the step's wrong-answer penalty, unset resolved to the
// default.
func (s ScenarioStep) WrongPenalty() float64 {
	if s.QuizWrongPenalty == nil {
		return DefaultQuizWrongPenalty
	}
	return *s.QuizWrongPenalty
}

// QuizScoringProblem says what is wrong with a quiz scoring setting, or "".
// Binding tags are inert on entity routes, so the step hooks and the import
// validation both call this.
func QuizScoringProblem(mode string, penalty *float64) string {
	switch mode {
	case "", QuizScoringAllOrNothing, QuizScoringPartial, QuizScoringPartialQuestionFloor:
	default:
		return fmt.Sprintf("quiz_scoring_mode %q is not one of %s, %s, %s", mode, QuizScoringAllOrNothing, QuizScoringPartial, QuizScoringPartialQuestionFloor)
	}
	if penalty != nil && (*penalty < 0 || *penalty > MaxQuizWrongPenalty || math.IsNaN(*penalty)) {
		return fmt.Sprintf("quiz_wrong_penalty %v must be between 0 and %v", *penalty, MaxQuizWrongPenalty)
	}
	return ""
}

// NormalizeFlagStep is the one rule linking a step's type to its flag: a step
// carries a flag exactly when it is a flag step.
//
// has_flag still promotes a terminal (or undeclared) step to a flag step,
// because that is how KillerCoda imports and the editor's legacy checkbox say
// "flag step". It never adds a flag to a quiz or info step, and it never
// removes one from a flag step: the editor creates flag steps with has_flag
// false, and those must still get their flag.
func NormalizeFlagStep(stepType string, hasFlag bool) (string, bool) {
	if stepType == "" {
		stepType = StepTypeTerminal
	}
	if hasFlag && stepType == StepTypeTerminal {
		stepType = StepTypeFlag
	}
	return stepType, stepType == StepTypeFlag
}

// BeforeSave applies NormalizeFlagStep to every struct write — create, save,
// seed, import, duplicate. A PATCH writes a column map that this cannot see;
// scenarioHooks.ScenarioStepFlagHook applies the same rule there.
func (s *ScenarioStep) BeforeSave(*gorm.DB) error {
	s.StepType, s.HasFlag = NormalizeFlagStep(s.StepType, s.HasFlag)
	return nil
}

// MigrateFlagStepConsistency applies NormalizeFlagStep to the rows written
// before it existed: terminal steps with a flag were dead ends (Verify refused,
// no flag input), and flag steps without one generated no flag. Idempotent.
func MigrateFlagStepConsistency(db *gorm.DB) {
	repairs := []struct{ what, sql string }{
		{"terminal steps with a flag promoted to flag steps",
			"UPDATE scenario_steps SET step_type = 'flag' WHERE has_flag = true AND (step_type = 'terminal' OR step_type = '' OR step_type IS NULL)"},
		{"untyped steps given the terminal type",
			"UPDATE scenario_steps SET step_type = 'terminal' WHERE step_type = '' OR step_type IS NULL"},
		{"flag steps given their flag",
			"UPDATE scenario_steps SET has_flag = true WHERE step_type = 'flag' AND has_flag = false"},
		{"non-flag steps cleared of a flag",
			"UPDATE scenario_steps SET has_flag = false WHERE step_type <> 'flag' AND has_flag = true"},
	}
	for _, r := range repairs {
		res := db.Exec(r.sql)
		if res.Error != nil {
			log.Printf("[FLAG-STEP-MIGRATION] %s: %v", r.what, res.Error)
			return
		}
		if res.RowsAffected > 0 {
			log.Printf("[FLAG-STEP-MIGRATION] %d %s", res.RowsAffected, r.what)
		}
	}
}

// CanReset reports whether the step has a setup of its own that
// reprovision-step can run again: without one there is nothing to reset.
func (s ScenarioStep) CanReset() bool {
	return s.BackgroundScript != ""
}
