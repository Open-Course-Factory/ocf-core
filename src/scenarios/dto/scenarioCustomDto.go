package dto

import (
	"time"

	"soli/formations/src/scenarios/models"
	terminalDto "soli/formations/src/terminalTrainer/dto"

	"github.com/google/uuid"
)

// SessionResponse - DTO for scenario session information
type SessionResponse struct {
	ID                string  `json:"id"`
	ScenarioID        string  `json:"scenario_id"`
	UserID            string  `json:"user_id"`
	TrainerID         *string `json:"trainer_id,omitempty"`
	TerminalSessionID string  `json:"terminal_session_id"`
	CurrentStep       int     `json:"current_step"`
	Status            string  `json:"status"`
	ProvisioningPhase string  `json:"provisioning_phase,omitempty"`
	// ProvisioningTimeoutSeconds is the running step's effective timeout, set
	// only while Status is "provisioning". A client that polls this endpoint
	// after a reload never saw the advance response, so it needs the ceiling
	// from here to know when to stop waiting.
	ProvisioningTimeoutSeconds int `json:"provisioning_timeout_seconds,omitempty"`
	// Preparation is what the platform is doing on each of the run's machines,
	// set while the run is built and once its build has failed.
	Preparation *RunPreparation `json:"preparation,omitempty"`
	// ClockStartsOnOpen says the run was prepared for the learner and its
	// clock starts on their first console attach: the page re-reads the run
	// until it is false to show the restarted clock.
	ClockStartsOnOpen bool `json:"clock_starts_on_open,omitempty"`
	// ResumeMode says how the run is resumed, with the same values as
	// MySessionResponse.ResumeMode; empty when it cannot be.
	ResumeMode string `json:"resume_mode,omitempty"`
	// SessionUser is the uid the learner's console runs as; absent, root.
	// A machine in the learner's browser opens its console with it.
	SessionUser *int     `json:"session_user,omitempty"`
	// MachineApps are the apps a machine in the learner's browser offers in
	// unkernel's desktop launcher.
	MachineApps []string `json:"machine_apps,omitempty"`
	// MachineDisplay is what that machine shows: "terminal" or "desktop"
	// (models.ScenarioMachineDisplay*); empty means terminal.
	MachineDisplay string `json:"machine_display,omitempty"`
	// MachineMemoryMiB is that machine's memory, from the scenario's size
	// (services.LocalMachineMemoryMiB).
	MachineMemoryMiB int `json:"machine_memory_mib,omitempty"`
	// MachineCPUs is that machine's vCPUs, from the scenario's size
	// (services.LocalMachineCPUs); the browser may allow fewer.
	MachineCPUs int `json:"machine_cpus,omitempty"`
	// MachineBoot is how that machine boots: the platform's defaults with the
	// scenario's overrides, every key set (services.LocalMachineBootFor).
	MachineBoot *models.LocalMachineBoot `json:"machine_boot,omitempty"`
	// Layers and TemplateLayer are what that machine boots over its base image,
	// as RunLabMachine's: for a lone machine only, a lab run's being with each
	// of its machines (Lab).
	Layers        []string       `json:"layers,omitempty"`
	TemplateLayer *TemplateLayer `json:"template_layer,omitempty"`
	// Relay is how that machine reaches the internet; absent, it stays
	// offline (terminalServices.LocalMachineRelayFor).
	Relay *terminalDto.LocalMachineRelayAccess `json:"relay,omitempty"`
	// CanContinueOnServers is whether POST /scenario-sessions/:id/continue-on-servers
	// can move this run (services.MayContinueOnServers); the launch's own
	// refusals, such as the budget, may still answer it.
	CanContinueOnServers bool `json:"can_continue_on_servers"`
	// GroupName, ParentGroupName, OrganizationName and DueAt describe the
	// assignment the run goes through (services.RunAssignmentOf). Each is
	// absent when it does not apply, and a run with no assignment has none.
	// Hostname is the scenario's name for the run's machine; absent when it
	// names none.
	Hostname         string `json:"hostname,omitempty"`
	GroupName        string `json:"group_name,omitempty"`
	ParentGroupName  string `json:"parent_group_name,omitempty"`
	OrganizationName string `json:"organization_name,omitempty"`
	DueAt       *time.Time `json:"due_at,omitempty"`
	IsPreview   bool     `json:"is_preview,omitempty"`
	Grade       *float64 `json:"grade,omitempty"`
	// GradeWithheld means Grade was left out until the teacher publishes the
	// class's exam results.
	GradeWithheld bool      `json:"grade_withheld,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	// ReadyAt is when the learner first opened the console. Once the run is
	// completed, DurationSeconds runs from it and Plausible says whether no
	// step came faster than its challenge allows (services.ChallengeTiming).
	ReadyAt *time.Time `json:"ready_at,omitempty"`
	// ServerTime is the server's clock when it answered: a page counts a
	// clock from ReadyAt against it, not against its own computer's clock.
	ServerTime      time.Time `json:"server_time"`
	DurationSeconds *int      `json:"duration_seconds,omitempty"`
	Plausible       *bool     `json:"plausible,omitempty"`
	// HintsUsed is how many hints the run revealed, all steps together.
	HintsUsed int `json:"hints_used"`
	// PenaltySeconds is what the hints revealed so far add to a challenge's
	// time; DurationSeconds includes it.
	PenaltySeconds int `json:"penalty_seconds"`
	// ResultShare signs a challenge run's plausible time and hints, for the
	// link that shares it (services.SignChallengeResult); absent otherwise.
	ResultShare string `json:"result_share,omitempty"`
	// ChallengeLevel is the level of a challenge the run's lab is, discovery
	// or expert; absent for any other lab.
	ChallengeLevel string `json:"challenge_level,omitempty"`
	// ScenarioText is the scenario's own prose in the language this session was
	// started in. Served from here rather than left to the client to fetch,
	// because the session is what knows the locale — a client asking the plain
	// scenario endpoint gets the source language and has no way to tell.
	ScenarioText *SessionScenarioText `json:"scenario_text,omitempty"`
	// Runtime is what runs the run's machines, as the run stores it
	// (ScenarioSession.Machine): "incus" for the servers, "local" for the
	// learner's browser. Capabilities is what that runtime can do for this
	// run; the page reads them rather than the runtime's name.
	Runtime      string                          `json:"runtime"`
	Capabilities terminalDto.RuntimeCapabilities `json:"capabilities"`
	// Console is how the page reaches the run's terminal's console; absent
	// while the run has no terminal.
	Console *terminalDto.ConsoleRoute `json:"console,omitempty"`
	// Lab is the run's network when the run is a lab run (several machines,
	// or switches): what the learner page draws, and each machine's terminal
	// to open. Absent for a run of one machine on no switch.
	Lab *RunLab `json:"lab,omitempty"`
}

// SessionScenarioText is the briefing, the farewell, and the names around them.
type SessionScenarioText struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	IntroText   string `json:"intro_text,omitempty"`
	FinishText  string `json:"finish_text,omitempty"`
}

// MessageResponse - DTO for simple message responses
type MessageResponse struct {
	Message string `json:"message"`
}

// ImportScenarioInput - DTO for importing a scenario from a git repository
type ImportScenarioInput struct {
	GitRepository string `json:"git_repository" binding:"required"`
	GitBranch     string `json:"git_branch,omitempty"` // defaults to "main"
	SourcePath    string `json:"source_path,omitempty"`
}

// StepProvisioningStatus reports what happened to the container after an
// advance. It is embedded in every advance response (and so inlined in their
// JSON) so the three endpoints speak one language about it.
//
// The three fields are mutually exclusive in practice: setup either moved to
// the background, failed inline, or finished inline with nothing to report.
type StepProvisioningStatus struct {
	// NextStepProvisioning is true only when setup actually moved to the
	// background and the session is now "provisioning". The client must poll
	// the session until it clears before showing the step. Setup that ran and
	// finished inline reports nothing — the step is already playable.
	NextStepProvisioning bool `json:"next_step_provisioning,omitempty"`
	// ProvisioningTimeoutSeconds is the step's effective timeout, set only
	// alongside NextStepProvisioning. Clients derive their poll ceiling from
	// it rather than guessing a constant that a long step would outlive.
	ProvisioningTimeoutSeconds int `json:"provisioning_timeout_seconds,omitempty"`
	// NextStepProvisioningFailed is true when setup ran inline and failed. The
	// advance still stands (the flag is burned, it is never rolled back), so
	// this is the client's cue to offer a retry via reprovision-step.
	//
	// Deliberately a bare boolean: background scripts carry flags, passwords
	// and puzzle internals, so no script output may reach the learner. The
	// details stay in the server log.
	NextStepProvisioningFailed bool `json:"next_step_provisioning_failed,omitempty"`
}

// VerifyStepResponse - DTO for verify step results
type VerifyStepResponse struct {
	Passed   bool   `json:"passed"`
	Output   string `json:"output,omitempty"`
	NextStep *int   `json:"next_step,omitempty"`
	// WaitingAtGate: the step is done, but the class's step gate keeps the
	// learner from entering the next one until the teacher releases it.
	WaitingAtGate bool `json:"waiting_at_gate"`
	StepProvisioningStatus
}

// TestVerifyScriptInput - DTO for trying a candidate verify script on a preview
type TestVerifyScriptInput struct {
	Script string `json:"script"`
}

// TestVerifyScriptResponse - DTO for the result of a candidate verify script
type TestVerifyScriptResponse struct {
	Passed     bool   `json:"passed"`
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`
	DurationMs int64  `json:"duration_ms"`
}

// ReprovisionStepInput - DTO for re-running the current step's setup
type ReprovisionStepInput struct {
	// Force tells the step script to redo work its idempotency markers would
	// otherwise skip (exported as FORCE=1).
	Force bool `json:"force,omitempty"`
}

// ReprovisionStepResponse - DTO for a reprovisioning request
type ReprovisionStepResponse struct {
	StepOrder int `json:"step_order"`
	// Status is the session status right after the call: "provisioning" when
	// the setup runs in the background and the client must poll until it
	// clears, "active" when it already finished.
	Status string `json:"status"`
}

// SkipToStepInput - DTO for a trainer moving a learner's run to a later step
type SkipToStepInput struct {
	StepOrder int `json:"step_order"`
}

// SkipToStepResponse - DTO for the result of a skip
type SkipToStepResponse struct {
	StepOrder int `json:"step_order"`
	StepProvisioningStatus
}

// SubmitFlagInput - DTO for submitting a flag answer
type SubmitFlagInput struct {
	Flag string `json:"flag" binding:"required,max=1000"`
}

// SubmitFlagResponse - DTO for flag submission results
type SubmitFlagResponse struct {
	Correct  bool   `json:"correct"`
	Message  string `json:"message,omitempty"`
	NextStep *int   `json:"next_step,omitempty"`
	// WaitingAtGate: see VerifyStepResponse.
	WaitingAtGate bool `json:"waiting_at_gate"`
	StepProvisioningStatus
}

// CurrentStepResponse - DTO for current step information
type CurrentStepResponse struct {
	StepOrder int `json:"step_order"`
	// Position is the step's 1-based index among the scenario's ordered
	// steps — the ONLY value clients may display as "step N of M". Orders
	// are data-driven (0- or 1-based depending on authoring path), so
	// arithmetic on StepOrder renders "Étape 3 / 2" on 1-based scenarios.
	Position int `json:"position"`
	// StepOrders lists every step's Order in display order, so a client can
	// map a display position back to the order it must navigate to.
	StepOrders            []int                 `json:"step_orders,omitempty"`
	// StepTypes is each step's type, paired with StepOrders. The learner's
	// copy of the scenario has no steps, so this is how a client knows the
	// kind of step that comes next and lays it out before loading it.
	StepTypes             []string              `json:"step_types,omitempty"`
	TotalSteps            int                   `json:"total_steps"`
	Title                 string                `json:"title"`
	Text                  string                `json:"text,omitempty"`
	Hint                  string                `json:"hint,omitempty"`
	HintsTotalCount       int                   `json:"hints_total_count"`
	HintsRevealed         int                   `json:"hints_revealed"`
	Status                string                `json:"status"`
	HasFlag               bool                  `json:"has_flag"`
	StepType              string                `json:"step_type"`
	// Machine is the lab machine the step runs on, whose terminal the page
	// shows; empty is the main machine.
	Machine               string                `json:"machine,omitempty"`
	TextContent           string                `json:"text_content,omitempty"`
	Questions             []CurrentStepQuestion `json:"questions,omitempty"`
	ShowImmediateFeedback bool                  `json:"show_immediate_feedback"`
	QuizScoringMode       string                `json:"quiz_scoring_mode,omitempty"`
	QuizWrongPenalty      float64               `json:"quiz_wrong_penalty"`
	ShowTerminal          bool                  `json:"show_terminal,omitempty"`
	// QuizAnswers and QuizResult replay a submitted quiz when the learner goes
	// back to it: their answers and the correction they saw on submitting.
	// Only where that correction was shown (immediate feedback, or a preview);
	// an exam step never sends them.
	QuizAnswers map[uuid.UUID]string `json:"quiz_answers,omitempty"`
	QuizResult  *SubmitQuizResponse  `json:"quiz_result,omitempty"`
	// WaitingAtGate: the current step is completed and the class's step gate
	// still keeps the learner from the next one.
	WaitingAtGate bool `json:"waiting_at_gate"`
	// Resettable: the step has a setup of its own that reprovision-step can
	// run again. Without one there is nothing to reset, and no button for it.
	Resettable bool `json:"resettable"`
}

// CurrentStepQuestion - sanitized public DTO for a quiz question.
// CRITICAL: this DTO MUST NOT include CorrectAnswer or Explanation — those
// would leak the answer to the student. Post-submission results expose them
// via QuizQuestionResult.
type CurrentStepQuestion struct {
	ID           uuid.UUID `json:"id"`
	Order        int       `json:"order"`
	QuestionText string    `json:"question_text"`
	QuestionType string    `json:"question_type"`
	Options      string    `json:"options,omitempty"`
}

// SubmitQuizInput - DTO for submitting a quiz answer set
type SubmitQuizInput struct {
	Answers map[uuid.UUID]string `json:"answers" binding:"required"`
}

// SubmitQuizResponse - DTO for quiz submission results.
// Score, CorrectCount and PerQuestionResults are only populated in learning
// mode (show_immediate_feedback=true) or in a preview session; exam mode
// returns the question count alone so neither the grade nor the correct
// answers reach the learner's browser.
type SubmitQuizResponse struct {
	Score              *float64             `json:"score,omitempty"`
	CorrectCount       *int                 `json:"correct_count,omitempty"`
	Total              int                  `json:"total"`
	PerQuestionResults []QuizQuestionResult `json:"per_question_results,omitempty"`
	NextStep           *int                 `json:"next_step,omitempty"`
	// WaitingAtGate: see VerifyStepResponse.
	WaitingAtGate bool `json:"waiting_at_gate"`
	StepProvisioningStatus
}

// QuizQuestionResult - per-question result returned after a LEARNING-mode
// submission, where revealing the correct answer and explanation is the
// point. Exam mode omits these entirely (the teacher's flag controls the
// API payload, not just the UI rendering).
type QuizQuestionResult struct {
	QuestionID    uuid.UUID `json:"question_id"`
	Correct       bool      `json:"correct"`
	CorrectAnswer string    `json:"correct_answer,omitempty"`
	Explanation   string    `json:"explanation,omitempty"`
	// OptionPoints is set on a question scored by the option picked; the
	// correction then shows EarnedPoints out of MaxPoints, not right/wrong.
	OptionPoints string  `json:"option_points,omitempty"`
	EarnedPoints float64 `json:"earned_points"`
	MaxPoints    float64 `json:"max_points"`
}

// RevealHintResponse - DTO for revealing a progressive hint
type RevealHintResponse struct {
	Level   int    `json:"level"`
	Content string `json:"content"`
	Total   int    `json:"total"`
}

// SeedScenarioInput is the one JSON shape of a scenario: what the seed and
// import-json endpoints accept, and what the JSON export produces. Export then
// import is an identity, so a scenario can leave the platform, be edited by
// hand or by an assistant, and come back without losing anything.
//
// ocf-front's src/utils/scenarioAiPrompt.ts documents this contract for
// teachers' AI assistants; update it with any change here.
//
// Ownership is not part of it: the organization, the author and whether the
// scenario is public come from the route that imports it, never from the file.
//
// On a re-import over an existing scenario, the optional fields below that say
// "absent keeps" leave the stored value alone when they are missing, because
// older files and the challenges seeder do not carry them.
type SeedScenarioInput struct {
	Title                string `json:"title" binding:"required,max=1000"`
	Description          string `json:"description,omitempty" binding:"max=1000"`
	Difficulty           string `json:"difficulty,omitempty"`
	EstimatedTimeMinutes int    `json:"estimated_time_minutes,omitempty"`
	InstanceType         string `json:"instance_type"`
	// Hostname is the terminal's name. Absent keeps.
	Hostname         string `json:"hostname,omitempty"`
	// ShellPrompt is the learner's PS1 (models.Scenario.ShellPrompt). Absent
	// keeps; "" goes back to the image's prompt.
	ShellPrompt      *string `json:"shell_prompt,omitempty"`
	OsType           string `json:"os_type,omitempty"`
	FlagsEnabled     bool   `json:"flags_enabled"`
	AllowedFlagPaths string `json:"allowed_flag_paths,omitempty"`
	CrashTraps       bool   `json:"crash_traps"`
	// PortExposureAllowed is a pointer so that absent keeps: a re-seed that
	// does not mention it must not switch exposure off.
	PortExposureAllowed *bool `json:"port_exposure_allowed,omitempty"`
	// ServerTrial makes the lab the showcase a browser-only plan may run on a
	// server (models.Scenario.ServerTrial); platform administrators only.
	// Absent keeps on a re-seed.
	ServerTrial *bool `json:"server_trial,omitempty"`
	// Kind is course or challenge (models.ScenarioKind*). A pointer so that
	// absent keeps on a re-seed, and absent on a new scenario means course.
	Kind *string `json:"kind,omitempty"`
	// TagKeys are the keys of the platform's tags the lab carries, in order. A
	// pointer so that absent keeps on a re-seed, and absent on a new scenario
	// means none.
	TagKeys *[]string `json:"tag_keys,omitempty"`
	// AllowRewiring lets the learner of a lab run cut and restore its cables.
	// Absent keeps on a re-import; exported only when true.
	AllowRewiring *bool `json:"allow_rewiring,omitempty"`
	// NeedsDesktop says the lab runs only where a desktop of it can be shown
	// (models.Scenario.NeedsDesktop). Absent keeps on a re-seed.
	NeedsDesktop *bool `json:"needs_desktop,omitempty"`
	// Machine is where runs of the scenario run (models.ScenarioMachine*).
	// A pointer so that absent keeps on a re-seed, and absent on a new
	// scenario means Incus.
	Machine *string `json:"machine,omitempty"`
	// MachineApps names the apps a run's machine in the learner's browser
	// offers to install (models.LocalMachineApps). Absent keeps.
	MachineApps []string `json:"machine_apps,omitempty"`
	// MachineLayers names the image layers a run's machine in the learner's
	// browser boots over the network layer (models.LocalMachineLayers).
	// Absent keeps.
	MachineLayers []string `json:"machine_layers,omitempty"`
	// MachineDisplay is what that machine shows (models.ScenarioMachineDisplay*).
	// Absent keeps on a re-seed, and means a terminal on a new scenario.
	MachineDisplay *string `json:"machine_display,omitempty"`
	// MachineBoot is the boot keys that machine sets over the platform's
	// defaults, never append. Absent keeps on a re-seed.
	MachineBoot *models.LocalMachineBoot `json:"machine_boot,omitempty"`
	// MachineNetwork gives that machine the internet through the relays
	// (models.Scenario.MachineNetwork). Absent keeps on a re-seed.
	MachineNetwork *bool `json:"machine_network,omitempty"`
	// SessionUser is the uid the learner's console runs as. Absent means the
	// distribution decides, which is root — fine for every scenario whose
	// lesson is not "the kernel said no". On a re-seed, absent keeps the
	// scenario's current one, as for the archive.
	SessionUser *int `json:"session_user,omitempty"`
	// IsPublic is honoured only on the platform-level seed and import routes,
	// and never exported. Absent keeps: a bool that decoded as false used to
	// unpublish a catalogue scenario on every re-seed that forgot it.
	IsPublic    *bool  `json:"is_public,omitempty"`
	IntroText   string `json:"intro_text,omitempty" binding:"max=65536"`
	FinishText  string `json:"finish_text,omitempty" binding:"max=65536"`
	SetupScript string `json:"setup_script,omitempty"`
	// Objectives and Prerequisites are markdown shown on the scenario card.
	// Absent keeps.
	Objectives    string `json:"objectives,omitempty"`
	Prerequisites string `json:"prerequisites,omitempty"`
	// DefaultLocale names the language the fields above are written in, and
	// Locales every language the scenario is offered in. Absent keeps.
	DefaultLocale string   `json:"default_locale,omitempty"`
	Locales       []string `json:"locales,omitempty"`
	// CompatibleInstanceTypes names the distributions this scenario is built
	// for, most preferred first. Leave empty to keep matching on os_type alone.
	CompatibleInstanceTypes []string `json:"compatible_instance_types,omitempty"`
	// RequiredFeatures names the session features the scenario cannot run
	// without — currently "network". Same meaning as the archive importer's
	// field: the ocf-base profile is NIC-less, so a scenario whose setup
	// installs packages must ask for network or apt resolves nothing.
	//
	// The importer learned this and seeding did not, which left the two paths
	// disagreeing about what a scenario is allowed to declare — re-seeding a
	// scenario silently dropped the requirement it was imported with.
	RequiredFeatures []string `json:"required_features,omitempty"`
	// BuildFeatures names features held only while the container is
	// provisioned, then removed. Same meaning as the archive importer's field.
	BuildFeatures []string `json:"build_features,omitempty"`
	// Ports are the main machine's network interfaces (none is one, eth0),
	// which the topology block's cables plug into. Absent keeps.
	Ports []models.MachinePort `json:"ports,omitempty"`
	// Translations carry the scenario's own text in other languages. Absent
	// keeps; present replaces every scenario-level translation.
	Translations []SeedScenarioTranslationInput `json:"translations,omitempty"`
	// Lexicon is the scenario's vocabulary, in the shape PUT /lexicon takes.
	// Absent keeps; present replaces it.
	Lexicon []LexiconEntryInput `json:"lexicon,omitempty"`
	// Topology is the lab's network: its machines beyond the main one, its
	// switches and its cables. Absent is a single-machine lab on a new
	// scenario, and keeps the stored network on a re-import; present replaces
	// it. The machine fields above are the main machine's, unless the block
	// puts it on a template.
	Topology *SeedTopologyInput `json:"topology,omitempty"`
	Steps    []SeedStepInput    `json:"steps" binding:"required,min=1"`
}

// SeedTopologyInput is a lab's network, every reference by name.
type SeedTopologyInput struct {
	Machines []SeedLabMachineInput `json:"machines"`
	Switches []SeedLabSwitchInput  `json:"switches,omitempty"`
	Cables   []SeedLabCableInput   `json:"cables,omitempty"`
}

// SeedLabMachineInput is one machine of the lab. It names a public machine
// template (Template) or carries its machine inline (Machine), one of the two.
// Order 0 is the main machine: without a Template, its machine is the
// scenario's own fields, never inline.
type SeedLabMachineInput struct {
	Name     string            `json:"name"`
	Order    int               `json:"order"`
	X        float64           `json:"x,omitempty"`
	Y        float64           `json:"y,omitempty"`
	Color    string            `json:"color,omitempty"` // models.LabMachineColors; absent, automatic
	Template string            `json:"template,omitempty"`
	Machine  *SeedMachineInput `json:"machine,omitempty"`
	// SetupScript is what the lab adds to the machine, run at each launch
	// after its template's. For a main machine on a Template, the scenario's
	// own setup_script says the same: give one of the two.
	SetupScript string `json:"setup_script,omitempty"`
}

// SeedMachineInput is a machine written inline, with the scenario's own
// machine fields and their meaning, plus its network ports (none is one, eth0).
type SeedMachineInput struct {
	InstanceType            string                   `json:"instance_type"`
	Hostname                string                   `json:"hostname,omitempty"`
	ShellPrompt             *string                  `json:"shell_prompt,omitempty"`
	OsType                  string                   `json:"os_type,omitempty"`
	SessionUser             *int                     `json:"session_user,omitempty"`
	SetupScript             string                   `json:"setup_script,omitempty"`
	CompatibleInstanceTypes []string                 `json:"compatible_instance_types,omitempty"`
	RequiredFeatures        []string                 `json:"required_features,omitempty"`
	BuildFeatures           []string                 `json:"build_features,omitempty"`
	MachineApps             []string                 `json:"machine_apps,omitempty"`
	MachineLayers           []string                 `json:"machine_layers,omitempty"`
	MachineDisplay          *string                  `json:"machine_display,omitempty"`
	MachineBoot             *models.LocalMachineBoot `json:"machine_boot,omitempty"`
	Ports                   []models.MachinePort     `json:"ports,omitempty"`
}

// MainMachine is the scenario's own machine fields, as an inline machine.
func (in SeedScenarioInput) MainMachine() SeedMachineInput {
	return SeedMachineInput{
		InstanceType: in.InstanceType, Hostname: in.Hostname, ShellPrompt: in.ShellPrompt, OsType: in.OsType,
		SessionUser: in.SessionUser, SetupScript: in.SetupScript, CompatibleInstanceTypes: in.CompatibleInstanceTypes,
		RequiredFeatures: in.RequiredFeatures, BuildFeatures: in.BuildFeatures, MachineApps: in.MachineApps,
		MachineLayers: in.MachineLayers, MachineDisplay: in.MachineDisplay, MachineBoot: in.MachineBoot, Ports: in.Ports,
	}
}

// SeedLabSwitchInput is one switch of the lab: kind lab (the default) or internet.
type SeedLabSwitchInput struct {
	Name string  `json:"name"`
	Kind string  `json:"kind,omitempty"`
	X    float64 `json:"x,omitempty"`
	Y    float64 `json:"y,omitempty"`
}

// SeedLabCableInput plugs a machine's port into a switch, both by name. Vlan
// (1..4094) makes it an access port, TaggedVlans a trunk; neither, untagged.
type SeedLabCableInput struct {
	Machine     string `json:"machine"`
	Port        string `json:"port"`
	Switch      string `json:"switch"`
	Vlan        int    `json:"vlan,omitempty"`
	TaggedVlans []int  `json:"tagged_vlans,omitempty"`
	// The side each end is drawn on (models.CableSides); absent, automatic.
	MachineSide string `json:"machine_side,omitempty"`
	SwitchSide  string `json:"switch_side,omitempty"`
}

// SeedScenarioTranslationInput is one language's wording of the scenario's
// own text. An empty field falls back to the default locale.
type SeedScenarioTranslationInput struct {
	Locale        string `json:"locale"`
	Title         string `json:"title,omitempty"`
	Description   string `json:"description,omitempty"`
	Objectives    string `json:"objectives,omitempty"`
	Prerequisites string `json:"prerequisites,omitempty"`
	IntroText     string `json:"intro_text,omitempty"`
	FinishText    string `json:"finish_text,omitempty"`
}

// SeedQuestionInput - DTO for a quiz question inside a SeedStepInput
type SeedQuestionInput struct {
	Order        int    `json:"order"`
	QuestionText string `json:"question_text"`
	QuestionType string `json:"question_type"`
	// Options is a JSON array of strings, encoded as a string — the column's
	// own format. For multiple_choice, CorrectAnswer is the 0-based index of
	// the right option ("0", "1", …); for true_false it is "true" or "false".
	Options       string `json:"options,omitempty"`
	CorrectAnswer string `json:"correct_answer,omitempty"`
	Explanation   string `json:"explanation,omitempty"`
	Points        int    `json:"points,omitempty"`
	// OptionPoints gives a multiple_choice question's options their own
	// points, as a JSON array of ints encoded as a string, like Options.
	OptionPoints string `json:"option_points,omitempty"`
}

// SeedStepInput - DTO for a single step in a seed scenario. Steps are
// ordered by their position in the list.
type SeedStepInput struct {
	Title                    string              `json:"title" binding:"required,max=1000"`
	StepType                 string              `json:"step_type,omitempty"`
	ShowImmediateFeedback    bool                `json:"show_immediate_feedback,omitempty"`
	QuizScoringMode          string              `json:"quiz_scoring_mode,omitempty"`
	QuizWrongPenalty         *float64            `json:"quiz_wrong_penalty,omitempty"`
	Ungraded                 bool                `json:"ungraded,omitempty"`
	ShowTerminal             bool                `json:"show_terminal,omitempty"`
	TextContent              string              `json:"text_content,omitempty" binding:"max=65536"`
	HintContent              string              `json:"hint_content,omitempty" binding:"max=65536"`
	VerifyScript             string              `json:"verify_script,omitempty"`
	BackgroundScript         string              `json:"background_script,omitempty"`
	ForegroundScript         string              `json:"foreground_script,omitempty"`
	IntroEffect              string              `json:"intro_effect,omitempty"`
	IntroText                string              `json:"intro_text,omitempty" binding:"max=500"`
	OutroEffect              string              `json:"outro_effect,omitempty"`
	OutroText                string              `json:"outro_text,omitempty" binding:"max=500"`
	BackgroundTimeoutSeconds int                 `json:"background_timeout_seconds,omitempty"`
	BackgroundAsync          bool                `json:"background_async,omitempty"`
	HasFlag                  bool                `json:"has_flag"`
	FlagPath                 string              `json:"flag_path,omitempty"`
	FlagLevel                int                 `json:"flag_level,omitempty"`
	// Machine names the lab machine (topology) the step's scripts run on;
	// absent is the main machine.
	Machine   string              `json:"machine,omitempty"`
	Questions []SeedQuestionInput `json:"questions,omitempty"`
	// Translations carry this step's text in other languages. Absent keeps;
	// present replaces every translation of the step.
	Translations []SeedStepTranslationInput `json:"translations,omitempty"`
}

// SeedStepTranslationInput is one language's wording of a step. Scripts are
// never translated: they are one logic for every locale.
type SeedStepTranslationInput struct {
	Locale      string `json:"locale"`
	Title       string `json:"title,omitempty"`
	TextContent string `json:"text_content,omitempty"`
	HintContent string `json:"hint_content,omitempty"`
	IntroText   string `json:"intro_text,omitempty"`
	OutroText   string `json:"outro_text,omitempty"`
}

// ExportScenariosInput — request body for bulk export
type ExportScenariosInput struct {
	IDs []uuid.UUID `json:"ids" binding:"required,min=1"`
}

// LaunchScenarioInput - DTO for direct scenario launch (auto-provisions terminal)
type LaunchScenarioInput struct {
	ScenarioID     string `json:"scenario_id" binding:"required"`
	Backend        string `json:"backend,omitempty"`
	OrganizationID string `json:"organization_id,omitempty"`

	// Locale the session is built and read in. Empty means the scenario's own
	// content, which is what every client sends today.
	//
	// Deliberately not defaulted from the account's preferred language here.
	// Choosing a default needs to know which locales this scenario actually
	// offers — a scenario with no French would otherwise be stamped French and
	// silently serve English anyway — and that belongs with the launcher, which
	// is where a learner picks.
	Locale string `json:"locale,omitempty"`

	// LocalMachineUnavailable is why the learner's browser cannot run a
	// machine: "browser", "memory" or "device"; empty when it can. A By
	// account scenario then goes to a container, a Local one is refused (422,
	// reason local_machine_unavailable).
	LocalMachineUnavailable string `json:"local_machine_unavailable,omitempty"`
}

// LaunchScenarioResponse - DTO for launch, preview and resume results
type LaunchScenarioResponse struct {
	TerminalSessionID string `json:"terminal_session_id"`
	ScenarioSessionID string `json:"scenario_session_id"`
	// Machine is where the run runs: "incus", or "local" for a machine the
	// learner's browser boots.
	Machine string `json:"machine"`
	// MachineReason says why the run went where it did when the plan's
	// table alone does not: "quota", a By account run sent to the browser
	// because no container of it fits the learner's budget. Absent otherwise.
	MachineReason     string `json:"machine_reason,omitempty"`
	Status            string `json:"status"`
	ProvisioningPhase string `json:"provisioning_phase,omitempty"`
	// ProvisioningTimeoutSeconds is how long the build may take, set only
	// while Status is "provisioning": the client's poll deadline.
	ProvisioningTimeoutSeconds int `json:"provisioning_timeout_seconds,omitempty"`
}

// AvailableScenarioOutput - enriched scenario with launchability info
type AvailableScenarioOutput struct {
	ID                      uuid.UUID                    `json:"id"`
	Name                    string                       `json:"name"`
	Title                   string                       `json:"title"`
	Description             string                       `json:"description,omitempty"`
	Difficulty              string                       `json:"difficulty"`
	// Tags are the lab's tags in its order, named in the request's language.
	Tags                    []LabTagRef                  `json:"tags"`
	EstimatedTimeMinutes    int                          `json:"estimated_time_minutes"`
	InstanceType            string                       `json:"instance_type"`
	OsType                  string                       `json:"os_type,omitempty"`
	CompatibleInstanceTypes []ScenarioInstanceTypeOutput `json:"compatible_instance_types,omitempty"`
	RequiredFeatures        []string                     `json:"required_features,omitempty"`
	Launchable              bool                         `json:"launchable"`
	BlockReason             string                       `json:"block_reason,omitempty"`
	AvailableInstanceTypes  []string                     `json:"available_instance_types,omitempty"`
	// ActiveSessionID and ActiveTerminalSessionID name the run the learner
	// already has of this scenario, when there is one. They come from the same
	// evaluation the launch path uses, so a card can offer Resume from this one
	// response instead of correlating it against a separately fetched session
	// list that may be older than the page.
	ActiveSessionID         string `json:"active_session_id,omitempty"`
	ActiveTerminalSessionID string `json:"active_terminal_session_id,omitempty"`
	// ActiveSessionResumeMode says how that run is resumed: "live",
	// "paused" (its terminal must be started again first) or "rebuild" (its
	// container is gone and is rebuilt at the current step).
	ActiveSessionResumeMode string `json:"active_session_resume_mode,omitempty"`
	// ExamLocked means the learner used their exam attempt: no new run starts
	// until the teacher allows a retake. A run still in progress may be
	// resumed, which is why BlockReason stays session_exists then.
	ExamLocked bool `json:"exam_locked"`
	// ResolvedDistribution and ResolvedSize are what a launch would actually
	// use, after image matching and size fallback. InstanceType above is only
	// what the scenario asked for, and the two diverge routinely — an unknown
	// size falls back, and a scenario naming no image gets whichever the
	// backend offers. Callers must display these, never re-derive them:
	// duplicating the resolution rules in a client is how a launcher came to
	// label a distribution name as an unknown machine size.
	// Both are empty when resolution failed; BlockReason says why.
	ResolvedDistribution string `json:"resolved_distribution,omitempty"`
	ResolvedSize         string `json:"resolved_size,omitempty"`
	// LocalMachineMemoryMiB is the memory of the machines a run would get in
	// the learner's browser, a lab's together (services.LocalRunMemoryMiB); absent when a
	// run would go to a container. The card warns, or refuses a computer too
	// small, with it.
	LocalMachineMemoryMiB int `json:"local_machine_memory_mib,omitempty"`
	// LocalMachineMinCPUs is the fewest CPUs the learner's device needs for
	// that run, its machines' layers decide (services.LocalRunMinCPUs);
	// absent for no minimum, or when a run would go to a container.
	LocalMachineMinCPUs int `json:"local_machine_min_cpus,omitempty"`
	// Machine is where a launch would put the run ("incus" or "local") and
	// MachineReason why, as on LaunchScenarioResponse. Absent when the
	// launch would be refused before deciding.
	Machine       string `json:"machine,omitempty"`
	MachineReason string `json:"machine_reason,omitempty"`
	// MachineSetting is the scenario's own Machine value ("incus", "local"
	// or "by_account"): whether a browser that cannot run a machine blocks
	// the card (local) or launches it in a container (by_account).
	MachineSetting string `json:"machine_setting"`
	// MachineCount is how many machines the lab has, its main one included.
	MachineCount int `json:"machine_count"`
	// Preparation is what a launch would prepare, for the page to show while
	// the launch is answered.
	Preparation *RunPreparation `json:"preparation,omitempty"`
	IsPublic             bool   `json:"is_public"`
	AdminOnly            bool   `json:"admin_only,omitempty"`
	// CanManage says whether the caller may edit this scenario, by the rule
	// GET /scenarios/:id applies, so a card can offer Edit without asking.
	CanManage bool `json:"can_manage"`
	// CanRun says whether the caller may run this scenario with a class — read
	// it in full, preview, assign, export — by CanRunScenario.
	CanRun bool `json:"can_run"`

	// AvailableLocales are the languages this scenario can actually be started
	// in — the ones whose translation is complete and current, never merely
	// declared. Empty means single-language, and a launcher should show no
	// picker rather than one with a single entry.
	//
	// Like ResolvedDistribution above, this is resolved here on purpose:
	// deciding in a client which languages look ready enough is how the same
	// rule ends up written twice and drifting.
	AvailableLocales []string `json:"available_locales,omitempty"`

	// LocalisedText is this card's title and description in each language it is
	// offered in. Sent with the card rather than fetched per choice: the picker
	// sits beside these words, and a card that blanked while it asked the
	// server would make choosing a language feel like loading a page.
	LocalisedText map[string]ScenarioText `json:"localised_text,omitempty"`

	// StepCount is how many steps the lab has.
	StepCount int `json:"step_count"`
	// Assignments are the open assignments that bring this lab to the caller
	// in this context, one per class; none for a lab only the public
	// catalogue offers.
	Assignments []CardAssignment `json:"assignments,omitempty"`
}

// CardAssignment is where a lab of the catalogue belongs: the class (none for
// an assignment to the whole organization), the course the trainer files it
// under there, and when it is due.
type CardAssignment struct {
	GroupID    *uuid.UUID `json:"group_id,omitempty"`
	GroupName  string     `json:"group_name,omitempty"`
	CourseName string     `json:"course_name"`
	Deadline   *time.Time `json:"deadline,omitempty"`
}

// ScenarioText is what a catalogue card shows, in one language.
type ScenarioText struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// AssignmentProgressItem - per-scenario progress summary for a group's
// Scenarios tab. One item per scenario that has qualifying (non-preview)
// sessions from active group members. AvgGrade is nil when no member has
// completed the scenario.
type AssignmentProgressItem struct {
	ScenarioID     uuid.UUID `json:"scenario_id"`
	TotalCount     int       `json:"total_count"`
	CompletedCount int       `json:"completed_count"`
	AvgGrade       *float64  `json:"avg_grade"`
	// HasExamQuiz means the scenario has an exam-mode quiz step, so its
	// grades wait for the teacher to publish them.
	HasExamQuiz bool `json:"has_exam_quiz"`
}

// MySessionResponse - DTO for a learner's own scenario session
type MySessionResponse struct {
	ID                uuid.UUID  `json:"id"`
	ScenarioID        uuid.UUID  `json:"scenario_id"`
	ScenarioTitle     string     `json:"scenario_title"`
	TrainerID         *string    `json:"trainer_id,omitempty"`
	Status            string     `json:"status"`
	ProvisioningPhase string     `json:"provisioning_phase,omitempty"`
	Grade             *float64   `json:"grade,omitempty"`
	// GradeWithheld means Grade was left out until the teacher publishes the
	// class's exam results.
	GradeWithheld     bool       `json:"grade_withheld,omitempty"`
	// ExamLocked means the learner used their exam attempt on this scenario:
	// neither relaunch nor start-over is possible until a retake is allowed.
	ExamLocked        bool       `json:"exam_locked"`
	CurrentStep       int        `json:"current_step"`
	TotalSteps        int        `json:"total_steps"`
	CompletedSteps    int        `json:"completed_steps"`
	StartedAt         time.Time  `json:"started_at"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
	TerminalSessionID *string    `json:"terminal_session_id,omitempty"`
	// IsPreview marks an author's preview: the scenario editor finds the run it
	// may test verify scripts on by it.
	IsPreview bool `json:"is_preview"`
	// Resumable answers the only question the launcher actually asks of this
	// list: can the learner still return to this run? Status alone cannot say
	// so — a session stays "active" in the database until something notices its
	// terminal is gone — and a client re-deriving it from Status offered a
	// Resume button into a container deleted the day before, with no way to
	// start a fresh run. Computed with the same rule the launch path enforces.
	// True for any non-empty ResumeMode.
	Resumable bool `json:"resumable"`
	// ResumeMode says how the run is resumed: "live" (reattach to the running
	// terminal), "paused" (start the stopped terminal again, back at the
	// same step) or "rebuild" (the container is gone: a new one is built as
	// the learner left it). Empty when the run cannot be resumed.
	ResumeMode string `json:"resume_mode,omitempty"`
	// EndsOnStop says stopping the run ends it (crash traps, a preview):
	// otherwise a stop pauses it, or it is rebuilt where the learner left it.
	EndsOnStop bool `json:"ends_on_stop"`
	// OrganizationID and Locale are where and in which language the run is
	// played, so "Start over" relaunches it there: the organization its
	// terminal was filed under (else its scenario's), and the locale it was
	// started in. Empty for none.
	OrganizationID *uuid.UUID `json:"organization_id,omitempty"`
	Locale         string     `json:"locale,omitempty"`
}

// SetLabPortInput cuts (false) or restores (true) a lab cable.
type SetLabPortInput struct {
	Connected *bool `json:"connected"`
}

// RunPreparation is how the build of a run is going, or on a lab's card, what
// a launch would build; the same on every runtime.
type RunPreparation struct {
	// ElapsedSeconds counts from the run's machines being created.
	// Absent on a card.
	ElapsedSeconds int `json:"elapsed_seconds,omitempty"`
	// UsualSeconds is the median time of this lab's latest builds on the same
	// runtime; absent without any.
	UsualSeconds *int `json:"usual_seconds,omitempty"`
	// Machines are in no order but the main one's, which is first.
	Machines []PreparedMachine `json:"machines"`
	// Switches are the lab's, the internet left out, on a card only: a run's
	// are in its lab.
	Switches []string `json:"switches,omitempty"`
}

// PreparedMachine is one machine of a run being built. A run of one machine
// leaves Name out; its card gives the machine's hostname, if any.
type PreparedMachine struct {
	Name              string `json:"name,omitempty"`
	TerminalSessionID string `json:"terminal_session_id,omitempty"` // absent on a card
	// Order, Color (RunLabMachine.Color) and Desktop (it shows a desktop, which
	// loads its own Linux) are on a card only: a run's are in its lab.
	Order   int    `json:"order,omitempty"`
	Color   string `json:"color,omitempty"`
	Desktop bool   `json:"desktop,omitempty"`
	// State is setup (its scripts run), ready, copied (ready, from its
	// template's build) or failed; absent until the build reaches it.
	State string `json:"state,omitempty"`
}

// RunLab is a lab run's network: its machines with their terminals, its
// switches and its cables, every reference by name.
type RunLab struct {
	// AllowRewiring says the learner may cut and restore cables
	// (POST /scenario-sessions/{id}/machines/{name}/ports/{port}).
	AllowRewiring bool `json:"allow_rewiring"`
	// RewiringSupported says whether the run's server can cut a cable as a
	// real one is cut (Incus 6.21+); false refuses every cut with
	// cable_cut_unsupported. Absent when tt-backend could not tell.
	RewiringSupported *bool           `json:"rewiring_supported,omitempty"`
	Machines          []RunLabMachine `json:"machines"`
	Switches          []RunLabSwitch  `json:"switches"`
	Cables            []RunLabCable   `json:"cables"`
}

// RunLabMachine is one machine of a lab run, in order (0 is the main one).
type RunLabMachine struct {
	Name  string  `json:"name"`
	Order int     `json:"order"`
	Kind  string  `json:"kind"` // the template's: server, client, router, ...
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	// Color is its colour on the drawing, one of models.LabMachineColors;
	// absent, the page's own choice.
	Color string `json:"color,omitempty"`
	// TerminalSessionID is the machine's terminal, which the console opens.
	TerminalSessionID string `json:"terminal_session_id"`
	// Console is how the page reaches that terminal's console; absent while
	// the machine has no terminal.
	Console *terminalDto.ConsoleRoute `json:"console,omitempty"`
	// NICs are the machine's cables in the run, each on the interface named
	// after its port, on every runtime. Internet says one plugs into the
	// internet switch (which the plan allowed). Layers are the image layers a
	// machine the page boots needs; MemoryMiB its memory, for the check that
	// the learner's device has room for the run.
	NICs      []RunLabNIC `json:"nics"`
	Internet  bool        `json:"internet,omitempty"`
	Layers    []string    `json:"layers,omitempty"`
	MemoryMiB int         `json:"memory_mib,omitempty"`
	// TemplateLayer is the layer that holds what the machine's setup script
	// leaves, to boot over Layers. The page may leave it out: ocf-core asks
	// the machine whether it has it before it skips the script.
	TemplateLayer *TemplateLayer `json:"template_layer,omitempty"`
	// Display is what the machine shows, terminal, desktop or none
	// (models.ScenarioMachineDisplay*): its template's, or terminal where the
	// runtime shows no desktop. Apps are those a desktop offers in its launcher.
	Display string   `json:"display"`
	Apps    []string `json:"apps,omitempty"`
	// Relay is how a machine the page runs on the internet switch reaches the
	// internet (terminalServices.LocalMachineRelayFor); absent, it has none.
	Relay *terminalDto.LocalMachineRelayAccess `json:"relay,omitempty"`
	// Offline says the machine runs without the internet: the plan does
	// not grant it, or a trainer cut it.
	Offline bool `json:"-"`
	// MachineLayers are its template's own image layers, which Layers boots
	// over the network layer.
	MachineLayers []string `json:"-"`
	// SessionUser is the uid the machine's console runs as, its template's;
	// absent, root, on every runtime.
	SessionUser *int `json:"session_user,omitempty"`
	// The equipment the machine was started with: its distribution's
	// catalogue name, its size, and that size's vCPUs and memory.
	Distribution string  `json:"distribution,omitempty"`
	Size         string  `json:"size,omitempty"`
	VCPU         float64 `json:"vcpu,omitempty"`
	MemoryMB     int     `json:"memory_mb,omitempty"`
}

// TemplateLayer is an image layer built from a machine template: where to
// fetch it, its bytes, and the images it fits (the base, then the layers under
// it), each by the first 16 characters of its SHA-256.
type TemplateLayer struct {
	URL  string   `json:"url"`
	Size int64    `json:"size"`
	On   []string `json:"on"`
	// SHA256 is the file's whole SHA-256 (hex): the page refuses to mount
	// bytes that do not match. Absent for a layer built before it was kept.
	SHA256 string `json:"sha256,omitempty"`
}

// RunLabNIC is one cable of a machine of a lab run, on the interface named
// Port, and whether it is plugged in.
type RunLabNIC struct {
	Port        string `json:"port"`
	Switch      string `json:"switch"`
	Vlan        int    `json:"vlan,omitempty"`
	TaggedVlans []int  `json:"tagged_vlans,omitempty"`
	Connected   bool   `json:"connected"`
}

// RunLabSwitch is one switch of a lab run: kind lab or internet.
type RunLabSwitch struct {
	Name string  `json:"name"`
	Kind string  `json:"kind"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
}

// RunLabCable plugs a machine's port into a switch.
type RunLabCable struct {
	Machine     string `json:"machine"`
	Port        string `json:"port"`
	Switch      string `json:"switch"`
	Vlan        int    `json:"vlan,omitempty"`
	TaggedVlans []int  `json:"tagged_vlans,omitempty"`
	// The side each end is drawn on (models.CableSides); absent, the page's
	// own choice.
	MachineSide string `json:"machine_side,omitempty"`
	SwitchSide  string `json:"switch_side,omitempty"`
	// Connected says the cable is plugged in right now, as tt-backend reads it:
	// the learner may have unplugged it, a trainer may have cut the internet,
	// or their plan does not grant it. Absent when tt-backend could not tell.
	Connected *bool `json:"connected,omitempty"`
}
