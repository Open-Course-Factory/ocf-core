package models

import (
	"fmt"
	entityManagementModels "soli/formations/src/entityManagement/models"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// OpenSessionStatuses are the statuses of a run that has started and has not
// reached a final state. Completed and abandoned are the final states.
//
// It is one set with two consequences, and every site that needs either reads
// it here: an open run occupies the learner's one-run-per-scenario slot, so a
// launch must find and resume (or replace) it rather than start a second; and
// an open run is the only kind that can be abandoned, by the learner, by a
// class reset, by an unassignment, by a scenario deletion, or by the deletion
// of its terminal.
//
// Six sites used to carry their own copy under two names ("blocking",
// "abandonable") and they had drifted: one lacked the historical in_progress,
// three lacked setup_failed — so after a class launch failed, each run could
// be abandoned by its learner but not reset by the trainer who had started it.
//
//   - in_progress is the historical name for a running session and still
//     appears on rows created before the rename.
//   - provisioning belongs here: leaving one behind hands the learner a
//     session they cannot use, and the unique partial index (which covers
//     'provisioning') then blocks a fresh start.
//   - setup_failed is terminal for the setup goroutine, which gates every
//     write on WHERE status='provisioning', so nothing can resurrect the row
//     after it flips.
var OpenSessionStatuses = []string{"active", "in_progress", "provisioning", "setup_failed"}

// CompletedRuns is the one definition of a lab completed by its learner: a
// completed run that is not a preview. The trainer dashboards count the same
// in a raw SQL aggregate (TeacherDashboardService.assignmentsProgressByGroup).
func CompletedRuns(q *gorm.DB) *gorm.DB {
	return q.Where("scenario_sessions.status = ? AND scenario_sessions.is_preview = ?", "completed", false)
}

// ScenarioSession represents a user's active session working through a scenario
type ScenarioSession struct {
	entityManagementModels.BaseModel
	ScenarioID        uuid.UUID  `gorm:"type:uuid;not null;index" json:"scenario_id"`
	UserID            string     `gorm:"type:varchar(255);not null;index" json:"user_id"`
	TerminalSessionID *string    `gorm:"type:varchar(255);index" json:"terminal_session_id,omitempty"`
	// Machine is where the run runs (ScenarioMachineIncus or
	// ScenarioMachineLocal), decided once when it starts: a rebuild gets the
	// same, whatever the switch, the plan or the scenario say by then.
	// It restates the terminal id's prefix (MachineOfTerminal), kept because
	// clients read it on the session (json "machine"): dropping it changes the API.
	Machine string `gorm:"type:varchar(20);default:'incus'" json:"machine"`
	// MachineReason is why the run went to Machine when the plan's table
	// alone does not say (services.MachineReasonQuota); "" otherwise.
	MachineReason string `gorm:"type:varchar(20);not null;default:''" json:"machine_reason,omitempty"`
	// SelfReported: the run started on a machine its learner holds
	// (Capabilities.LearnerOwnsMachine), where they could fake any check.
	// Kept when the run moves on: the steps it validated there stay theirs.
	SelfReported      bool       `gorm:"not null;default:false" json:"self_reported"`
	CurrentStep       int        `gorm:"default:0" json:"current_step"`
	Status            string     `gorm:"type:varchar(50);default:'active'" json:"status"` // provisioning, active, completed, abandoned, setup_failed
	ProvisioningPhase string     `gorm:"type:varchar(50);default:''" json:"provisioning_phase,omitempty"`
	StartedAt         time.Time  `gorm:"not null" json:"started_at"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
	// BuildSeconds is how long the launch's build took, 0 when it ran no
	// script, nil until it succeeds: the lab's usual time comes from it, and
	// whether the run still is being launched (RunPreparationOf).
	BuildSeconds *int `json:"-"`
	// ReadyAt is when the learner first opened the run's console: the start
	// of a challenge's clock, set once (MarkRunReady).
	ReadyAt *time.Time `json:"ready_at,omitempty"`
	// ChallengeNumber and ChallengeDevice mark a guest's run of a public
	// challenge, so its ready and finish are counted in challenge_events with
	// the device sent at start. Nil on every other run. Purged with the run.
	ChallengeNumber *int   `gorm:"index" json:"-"`
	ChallengeDevice string `gorm:"type:varchar(10);default:''" json:"-"`

	Grade             *float64   `gorm:"type:decimal(5,2)" json:"grade,omitempty"`
	TrainerID         *string    `gorm:"type:varchar(255)" json:"trainer_id,omitempty" mapstructure:"trainer_id"`
	IsPreview         bool       `gorm:"default:false" json:"is_preview,omitempty" mapstructure:"is_preview"`
	// RetakeAllowedAt is when the teacher released this run's submitted exam,
	// letting the learner start one more attempt (services.ExamLockedRuns).
	// The run and its grade stay as history.
	RetakeAllowedAt *time.Time `json:"retake_allowed_at,omitempty"`

	// Locale is fixed when the session starts and never changes. The container
	// was built in one language — its directories carry that language's names —
	// so a learner who switches the interface mid-run must keep reading the
	// language their world is actually in, or the text will send them to rooms
	// that do not exist. Empty means the scenario's default.
	Locale string `gorm:"type:varchar(10)" json:"locale,omitempty" mapstructure:"locale"`

	// ClockStartsOnOpen marks a run a trainer prepared for the learner ahead of
	// the slot: its time starts when the learner first opens its console
	// (StartedAt and the machines' expiry restart then), not when it was
	// built. Cleared on that first opening.
	ClockStartsOnOpen bool `gorm:"not null;default:false" json:"-"`

	// PendingForegroundOrder is the order of the step whose foreground script
	// is waiting for the learner's console. A build runs before any console is
	// attached, so the script is typed on the learner's first attach instead,
	// and only while the run is still on that step. Nil when nothing waits.
	PendingForegroundOrder *int `json:"-"`

	// RebuildFromTerminalID is set only while the run's environment is being
	// rebuilt (provisioning, phase "replay"): the terminal the run was on
	// before, whose container was gone. A rebuild that fails or stalls puts
	// the run back on it, so the run reads as rebuildable again rather than as
	// a live run on a half-built machine.
	RebuildFromTerminalID *string `gorm:"type:varchar(255)" json:"-"`

	// Relations
	StepProgress []ScenarioStepProgress `gorm:"foreignKey:SessionID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"step_progress,omitempty"`
	Flags        []ScenarioFlag         `gorm:"foreignKey:SessionID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"flags,omitempty"`
	Scenario     Scenario               `gorm:"foreignKey:ScenarioID" json:"-"`
}

// Implement interfaces for entity management system
func (s ScenarioSession) GetBaseModel() entityManagementModels.BaseModel {
	return s.BaseModel
}

func (s ScenarioSession) GetReferenceObject() string {
	return "ScenarioSession"
}

// TableName specifies the table name
func (ScenarioSession) TableName() string {
	return "scenario_sessions"
}

// UniqueActiveSessionIndex is the partial unique index on (user_id,
// scenario_id) over active/provisioning runs.
const UniqueActiveSessionIndex = "idx_unique_active_session"

// MigrateUniqueActiveSessionIndex creates a partial unique index to prevent
// duplicate active/provisioning sessions for the same user+scenario.
func MigrateUniqueActiveSessionIndex(db *gorm.DB) {
	indexName := UniqueActiveSessionIndex

	// Check if index already exists (idempotent)
	if db.Migrator().HasIndex(&ScenarioSession{}, indexName) {
		return
	}

	// Detect dialect for correct SQL syntax
	dialect := db.Dialector.Name()
	var sql string
	switch dialect {
	case "postgres":
		sql = fmt.Sprintf(
			`CREATE UNIQUE INDEX %s ON scenario_sessions (user_id, scenario_id) WHERE status IN ('active', 'provisioning')`,
			indexName,
		)
	case "sqlite":
		sql = fmt.Sprintf(
			`CREATE UNIQUE INDEX IF NOT EXISTS %s ON scenario_sessions (user_id, scenario_id) WHERE status IN ('active', 'provisioning')`,
			indexName,
		)
	default:
		fmt.Printf("MigrateUniqueActiveSessionIndex: unsupported dialect %s, skipping\n", dialect)
		return
	}

	if err := db.Exec(sql).Error; err != nil {
		fmt.Printf("MigrateUniqueActiveSessionIndex: failed to create index: %v\n", err)
	}
}

// MarkBrowserRunsSelfReported marks the runs that started in the learner's
// browser before ScenarioSession.SelfReported was kept: their machine column,
// still Local, is the only trace of it. Idempotent: a startup migration.
func MarkBrowserRunsSelfReported(db *gorm.DB) error {
	return db.Model(&ScenarioSession{}).Where("machine = ? AND self_reported = ?", ScenarioMachineLocal, false).
		Update("self_reported", true).Error
}
