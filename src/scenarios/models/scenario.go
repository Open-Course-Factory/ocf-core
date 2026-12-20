package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	entityManagementModels "soli/formations/src/entityManagement/models"
	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Scenario represents a hands-on interactive lab scenario
type Scenario struct {
	entityManagementModels.BaseModel
	Name           string     `gorm:"type:varchar(255);not null;index" json:"name"`
	Title          string     `gorm:"type:varchar(500);not null" json:"title"`
	Description    string     `gorm:"type:text" json:"description,omitempty"`
	Difficulty     string     `gorm:"type:varchar(50)" json:"difficulty"`        // beginner, intermediate, advanced
	// Minutes, not prose. It used to hold "90 minutes", which is a sentence in
	// one language: a French learner read it in English, and the three spellings
	// in use ("90 minutes", "10m", "") could not be compared or summed.
	EstimatedTimeMinutes int    `gorm:"not null;default:0" json:"estimated_time_minutes"`
	SourceType           string `gorm:"type:varchar(50)" json:"source_type"` // git, upload, builtin
	GitRepository        string `gorm:"type:varchar(1000)" json:"git_repository,omitempty"`
	GitBranch            string `gorm:"type:varchar(255);default:'main'" json:"git_branch"`
	SourcePath           string `gorm:"type:varchar(1000)" json:"source_path,omitempty"`
	FlagsEnabled         bool   `gorm:"default:false" json:"flags_enabled"`
	FlagSecret           string `gorm:"type:varchar(500)" json:"-"`                                                      // never exposed in API
	AllowedFlagPaths     string `gorm:"type:text" json:"allowed_flag_paths,omitempty" mapstructure:"allowed_flag_paths"` // comma-separated allowed path prefixes; empty = defaults
	CrashTraps           bool   `gorm:"default:false" json:"crash_traps"`
	// PortExposureAllowed lets learners of this scenario publish a port of
	// the lab at a public URL, when their plan allows it too. Off by default:
	// a lab is not a hosting account.
	PortExposureAllowed bool  `gorm:"default:false" json:"port_exposure_allowed"`
	// ServerTrial makes the lab the showcase a plan that runs labs in the
	// browser only may run on a server, to try the paid offer
	// (services.ScenarioMachine). Set by platform administrators only, through
	// the seed: a copy of the lab never carries it.
	ServerTrial bool `gorm:"default:false" json:"server_trial"`
	// Kind says what the lab is for: ScenarioKindCourse, the default, a lab
	// of the catalogue and of classes; ScenarioKindChallenge, a lab a public
	// challenge runs. Where it runs is Machine's business, not this one's.
	Kind string `gorm:"type:varchar(20);not null;default:'course'" json:"kind" mapstructure:"kind"`
	// Subject is what the lab teaches, one of the ScenarioSubject* values, ""
	// for none: the catalogue colours a lab by it.
	Subject string `gorm:"type:varchar(30);not null;default:''" json:"subject" mapstructure:"subject"`
	// AllowRewiring lets the learner of a lab run unplug and plug back its
	// machines' cables.
	AllowRewiring bool `gorm:"default:false" json:"allow_rewiring" mapstructure:"allow_rewiring"`
	// NeedsDesktop says the lab makes no sense without its desktop: a run of
	// it is refused where none can be shown (MachineSwitches.RunMachine). Off,
	// its templates' desktops are a preference, and a machine opens a terminal
	// where there is none. No default: NULL marks the labs of before it, for
	// DecideWhichLabsNeedTheirDesktop.
	NeedsDesktop bool `json:"needs_desktop" mapstructure:"needs_desktop"`
	// Machine says where a run of this scenario runs: one of the
	// ScenarioMachine* values. The platform switch, the learner's plan and the
	// run's assignment decide the rest at launch.
	Machine string `gorm:"type:varchar(20);default:'incus'" json:"machine" mapstructure:"machine"`
	// MachineNetwork gives a run's machine in the learner's browser the open
	// internet through the platform's relays, when the plan grants the
	// network too (services.LocalMachineRelayFor). Off: the Debian mirror only.
	MachineNetwork bool `gorm:"default:false" json:"machine_network" mapstructure:"machine_network"`

	Objectives     string     `gorm:"type:text" json:"objectives,omitempty"`
	Prerequisites  string     `gorm:"type:text" json:"prerequisites,omitempty"`
	IntroText      string     `gorm:"type:text" json:"intro_text,omitempty"`
	FinishText     string     `gorm:"type:text" json:"finish_text,omitempty"`
	CreatedByID    string     `gorm:"type:varchar(255)" json:"created_by_id"`
	OrganizationID *uuid.UUID `gorm:"type:uuid;index" json:"organization_id,omitempty"`
	IsPublic       bool       `gorm:"default:false" json:"is_public"`
	// DefaultLocale names the language the scenario's own fields are written
	// in. Empty means the content is simply itself — which is every scenario
	// that exists today, and stays valid.
	DefaultLocale string `gorm:"type:varchar(10)" json:"default_locale,omitempty" mapstructure:"default_locale"`

	// Locales is the JSON array of languages this scenario is offered in,
	// including the default. It is a declaration, not a measurement: a language
	// listed here may still be half translated, which is what the coverage
	// report is for.
	Locales string `gorm:"type:text" json:"locales,omitempty" mapstructure:"locales"`
	// Deprecated: content lives inline only (InlineFileBackedContent empties
	// these at startup). Kept for rollback safety; drop in the next release.
	SetupScriptID  *uuid.UUID `gorm:"type:uuid;index" json:"setup_script_id,omitempty" mapstructure:"setup_script_id"`
	IntroFileID    *uuid.UUID `gorm:"type:uuid;index" json:"intro_file_id,omitempty" mapstructure:"intro_file_id"`
	FinishFileID   *uuid.UUID `gorm:"type:uuid;index" json:"finish_file_id,omitempty" mapstructure:"finish_file_id"`
	// Archiving retires the scenario without deleting it — see NotArchived.
	entityManagementModels.Archivable

	// Relations
	Steps                  []ScenarioStep         `gorm:"foreignKey:ScenarioID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"steps,omitempty"`

	// Machines are the lab's machines. The main one (order 0) is the lab's
	// machine template: a path that loads a scenario to run, render or export
	// it checks Template(), which fails when the machines were not loaded.
	Machines []ScenarioMachine `gorm:"foreignKey:ScenarioID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	// Switches and Cables are the rest of the lab's network.
	Switches []ScenarioSwitch `gorm:"foreignKey:ScenarioID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	Cables   []ScenarioCable  `gorm:"foreignKey:ScenarioID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
}

// Implement interfaces for entity management system
func (s Scenario) GetBaseModel() entityManagementModels.BaseModel {
	return s.BaseModel
}

func (s Scenario) GetReferenceObject() string {
	return "Scenario"
}

// GetLocales parses the Locales JSON array. A scenario that declares none is
// single-language, and callers must treat that as "nothing to translate"
// rather than defaulting to a language nobody asked for.
func (s Scenario) GetLocales() ([]string, error) {
	if s.Locales == "" {
		return nil, nil
	}
	var locales []string
	if err := json.Unmarshal([]byte(s.Locales), &locales); err != nil {
		return nil, fmt.Errorf("invalid locales format (must be JSON array): %w", err)
	}
	return locales, nil
}

// ErrMachineTemplateNotLoaded is what reading a scenario's machine returns
// when the scenario was loaded without it, or has none. Never read that as an
// empty machine: an empty setup script or no features would run a broken lab.
var ErrMachineTemplateNotLoaded = errors.New("scenario machine template missing or not loaded")

// Template is the scenario's machine: its main machine's template. It fails
// when the machines were not loaded with their templates (or the scenario has
// no main machine) instead of answering with an empty one.
func (s *Scenario) Template() (*MachineTemplate, error) {
	main := s.MainMachine()
	if main == nil || main.MachineTemplate == nil {
		return nil, fmt.Errorf("scenario %s: %w", s.ID, ErrMachineTemplateNotLoaded)
	}
	return main.MachineTemplate, nil
}

// BeforeCreate gives a new scenario its main machine when it comes without
// one, on a machine template of its own (LabOwned) when the machine names
// none. GORM saves the machines (a has-many) after the scenario row, each
// template (a belongs-to of the machine) before its machine.
func (s *Scenario) BeforeCreate(tx *gorm.DB) error {
	if err := s.BaseModel.BeforeCreate(tx); err != nil {
		return err
	}
	main := s.ensureMainMachine()
	for i := range s.Machines {
		if template := s.Machines[i].MachineTemplate; template != nil {
			template.markImagesAddedBy(s.ID)
		}
	}
	if template := main.MachineTemplate; template != nil {
		if template.ID == uuid.Nil {
			template.LabOwned = true // made here, for this lab
		}
		template.takeLabIdentity(s)
	}
	return main.takeTemplateHostname(tx)
}

// ensureMainMachine returns the lab's main machine, adding one when it has
// none, with a new template when the machine names none.
func (s *Scenario) ensureMainMachine() *ScenarioMachine {
	main := s.MainMachine()
	if main == nil {
		s.Machines = append(s.Machines, ScenarioMachine{Order: MainMachineOrder})
		main = &s.Machines[len(s.Machines)-1]
	}
	if main.MachineTemplate == nil && main.MachineTemplateID == uuid.Nil {
		main.MachineTemplate = &MachineTemplate{}
	}
	return main
}

// takeLabIdentity names a lab's own new template after the lab, with its
// organization and author, so the template picker can list it. IsPublic stays
// off: publishing a machine is an administrator's call, not the lab's.
func (t *MachineTemplate) takeLabIdentity(lab *Scenario) {
	if t.Name != "" {
		return
	}
	t.Name = lab.Name
	t.Title = lab.Title
	t.Description = lab.Description
	t.OrganizationID = lab.OrganizationID
	t.CreatedByID = lab.CreatedByID
}

// TakeLabMachineIdentity makes t the lab's own template for its machine
// machineName: named after both, trimmed to what the columns hold, in the
// lab's organization.
func (t *MachineTemplate) TakeLabMachineIdentity(lab *Scenario, machineName string) {
	t.LabOwned = true
	t.Name = withSuffix(lab.Name, "-"+machineName, 255)
	t.Title = withSuffix(lab.Title, " ("+machineName+")", 500)
	t.OrganizationID = lab.OrganizationID
	t.CreatedByID = lab.CreatedByID
}

// ErrMachineColumnOnScenario refuses a scenario update that writes a machine
// column: the scenarios table may still hold the old copy of that column, and
// writing it there would lose the edit without a word.
var ErrMachineColumnOnScenario = errors.New("machine columns are written to the scenario's machine template")

// BeforeUpdate refuses a column update on a scenario model that carries a
// machine column: it guards the seed and importer Updates and any code like
// them, which send those columns through UpdateScenarioTemplate. GORM does not
// run it on the generic entity PATCH (its model is typed any); that path
// relies on ScenarioMachineTemplateHook.
func (s *Scenario) BeforeUpdate(tx *gorm.DB) error {
	updates, ok := tx.Statement.Dest.(map[string]any)
	if !ok {
		return nil
	}
	for _, column := range MachineTemplateColumns {
		if _, found := updates[column]; found {
			return fmt.Errorf("%q: %w", column, ErrMachineColumnOnScenario)
		}
	}
	return nil
}

// markImagesAddedBy records scenarioID as the lab that added each of the
// template's images that names none yet (ScenarioInstanceType.ScenarioID).
func (t *MachineTemplate) markImagesAddedBy(scenarioID uuid.UUID) {
	for i := range t.CompatibleInstanceTypes {
		if t.CompatibleInstanceTypes[i].ScenarioID == uuid.Nil {
			t.CompatibleInstanceTypes[i].ScenarioID = scenarioID
		}
	}
}

// HasFlagSteps reports whether any of the loaded steps is a flag step, by the
// NormalizeFlagStep rule. Steps must be loaded: a scenario read without them
// reports false.
func (s Scenario) HasFlagSteps() bool {
	return slices.ContainsFunc(s.Steps, func(st ScenarioStep) bool { return st.StepType == StepTypeFlag })
}

// featureNamesToMap converts a feature-name list into the map shape the
// composed-session API takes, propagating the parse error unchanged.
//
// Taking the accessor's two return values directly keeps required and build
// features on one conversion: they are the same list in the same shape sent to
// the same endpoint, and two copies would be free to drift.
func featureNamesToMap(features []string, err error) (map[string]bool, error) {
	if err != nil {
		return nil, err
	}
	if len(features) == 0 {
		return nil, nil
	}
	m := make(map[string]bool, len(features))
	for _, f := range features {
		m[f] = true
	}
	return m, nil
}

// TableName specifies the table name
func (Scenario) TableName() string {
	return "scenarios"
}

// What a scenario is for (Scenario.Kind).
const (
	ScenarioKindCourse    = "course"
	ScenarioKindChallenge = "challenge"
)

// ScenarioKindProblem says what is wrong with a scenario's kind, "" when
// nothing is. Empty is the column default, course.
func ScenarioKindProblem(kind string) string {
	switch kind {
	case "", ScenarioKindCourse, ScenarioKindChallenge:
		return ""
	}
	return fmt.Sprintf("kind %q is not one of %s, %s", kind, ScenarioKindCourse, ScenarioKindChallenge)
}

// What a lab teaches (Scenario.Subject).
const (
	ScenarioSubjectLinux       = "linux"    // Linux and the shell
	ScenarioSubjectSysadmin    = "sysadmin" // system administration
	ScenarioSubjectNetwork     = "network"
	ScenarioSubjectContainers  = "containers"
	ScenarioSubjectProgramming = "programming"
	ScenarioSubjectSecurity    = "security"
)

// ScenarioSubjects is the list a lab's subject is one of, in the order a
// picker shows them.
var ScenarioSubjects = []string{ScenarioSubjectLinux, ScenarioSubjectSysadmin, ScenarioSubjectNetwork,
	ScenarioSubjectContainers, ScenarioSubjectProgramming, ScenarioSubjectSecurity}

// ScenarioSubjectProblem says what is wrong with a lab's subject, "" when
// nothing is. Empty is no subject.
func ScenarioSubjectProblem(subject string) string {
	if subject == "" || slices.Contains(ScenarioSubjects, subject) {
		return ""
	}
	return fmt.Sprintf("subject %q is not one of %s", subject, strings.Join(ScenarioSubjects, ", "))
}

// Where a scenario runs. Incus: a container, always. Local: a machine in the
// learner's browser tab, for plans that allow it. ByAccount: a machine in the
// browser for plans that make it their default, a container for the others.
const (
	ScenarioMachineIncus     = terminalModels.RuntimeServer
	ScenarioMachineLocal     = terminalModels.RuntimeBrowser
	ScenarioMachineByAccount = "by_account"
)

// ScenarioMachineProblem says what is wrong with a scenario's machine value,
// "" when nothing is. Empty is the column default, Incus.
func ScenarioMachineProblem(machine string) string {
	switch machine {
	case "", ScenarioMachineIncus, ScenarioMachineLocal, ScenarioMachineByAccount:
		return ""
	}
	return fmt.Sprintf("machine %q is not one of %s, %s, %s", machine, ScenarioMachineIncus, ScenarioMachineLocal, ScenarioMachineByAccount)
}

// MachineCount is how many machines the lab has, its main one included. Its
// machines must be loaded.
func (s Scenario) MachineCount() int {
	return len(s.Machines)
}

// ExtraDiskGB is the GB of extra disks a run of the lab creates: every
// machine's template's disks. The machines' templates must be loaded.
func (s Scenario) ExtraDiskGB() int {
	total := 0
	for _, machine := range s.Machines {
		if machine.MachineTemplate == nil {
			continue
		}
		for _, disk := range machine.MachineTemplate.Disks {
			total += disk.SizeGB
		}
	}
	return total
}

// MachineSetting is the scenario's Machine value, empty read as Incus (the
// column default).
func (s Scenario) MachineSetting() string {
	if s.Machine == "" {
		return ScenarioMachineIncus
	}
	return s.Machine
}

// MachineMayRunLocally says a scenario whose machine value is machine may run
// in the learner's browser, for some plan; an Incus scenario never does.
func MachineMayRunLocally(machine string) bool {
	return machine == ScenarioMachineLocal || machine == ScenarioMachineByAccount
}

// MachineMayRunOnServers is whether a scenario of this Machine value runs on
// a server, for some plan or device; a Local one only ever runs in the browser.
func MachineMayRunOnServers(machine string) bool {
	return machine != ScenarioMachineLocal
}

// SettingProblem is what is wrong with one of a scenario's settings.
type SettingProblem struct {
	Field, Problem string
}

// SettingProblems checks the scenario's kind and its machine fields: machine,
// machine_apps, machine_display and machine_boot. None when all are valid.
// The last three live on the machine template, checked when the scenario
// carries one.
func (s Scenario) SettingProblems() []SettingProblem {
	_, localRunProblem := LocalLabRunProblem(s.Machine, LabNetwork{Machines: s.Machines, Switches: s.Switches, Cables: s.Cables})
	problems := collectSettingProblems([]SettingProblem{
		{"kind", ScenarioKindProblem(s.Kind)},
		{"subject", ScenarioSubjectProblem(s.Subject)},
		{"machine", ScenarioMachineProblem(s.Machine)},
		{"machine", localRunProblem},
	})
	if machine, err := s.Template(); err == nil {
		problems = append(problems, machine.MachineProblems()...)
	}
	return problems
}

// NeedsDesktopProblem refuses a lab that needs its desktop (NeedsDesktop) when
// none of its machines has one: no run of it could start. "" when nothing is
// wrong.
func NeedsDesktopProblem(needsDesktop bool, machines []ScenarioMachine) string {
	if !needsDesktop || slices.ContainsFunc(machines, func(m ScenarioMachine) bool {
		return m.MachineTemplate != nil && m.MachineTemplate.PrefersDesktop()
	}) {
		return ""
	}
	return "this lab needs its desktop (needs_desktop), but none of its machines has one: give one a desktop, or let the lab run without"
}

// Why a lab cannot run in the browser, as the page reads it: a contract with
// the network editor, which has its own words for each (LabNetwork.RefusedBy).
const (
	LocalLabRunOverLimits  = "browser_limits"
	LocalLabRunNoImage     = "browser_image"
	LocalLabRunNeedsServer = "browser_vm_or_disks"
)

// LocalLabRunProblem refuses a Local lab whose network the browser cannot run
// (LabNetwork.RefusedBy): such a lab runs in containers. It answers one of the
// LocalLabRun* keys and the sentence, both "" when nothing is wrong.
func LocalLabRunProblem(machine string, network LabNetwork) (reasonKey, problem string) {
	if machine != ScenarioMachineLocal {
		return "", ""
	}
	browser := terminalModels.BrowserCapabilities()
	reasonKey = network.RefusedBy(browser)
	switch reasonKey {
	case LocalLabRunOverLimits:
		problem = fmt.Sprintf("a lab runs in the browser with at most %d machines, %d switches and %d cables a machine: set it to run in containers first",
			browser.MaxMachines, browser.MaxSwitches, browser.MaxPortsPerMachine)
	case LocalLabRunNeedsServer:
		problem = "a machine of this lab is a virtual machine or has extra disks, which the browser cannot build: set it to run in containers first"
	case LocalLabRunNoImage:
		problem = "a machine of this lab needs a distribution the browser does not have (Debian only): set it to run in containers first"
	}
	return reasonKey, problem
}

// What a run's machine in the learner's browser shows: a terminal,
// unkernel's desktop with the scenario's MachineApps in its launcher, or
// nothing at all for a lab made only of quizzes. A "none" run still gets a
// machine, the scenario's own size: the learner just never sees it.
const (
	ScenarioMachineDisplayTerminal = "terminal"
	ScenarioMachineDisplayDesktop  = "desktop"
	ScenarioMachineDisplayNone     = "none"
)

// ScenarioMachineDisplayProblem says what is wrong with a scenario's
// machine_display value, "" when nothing is. Empty is the column default, a
// terminal.
func ScenarioMachineDisplayProblem(display string) string {
	switch display {
	case "", ScenarioMachineDisplayTerminal, ScenarioMachineDisplayDesktop, ScenarioMachineDisplayNone:
		return ""
	}
	return fmt.Sprintf("machine_display %q is not one of %s, %s, %s", display, ScenarioMachineDisplayTerminal, ScenarioMachineDisplayDesktop, ScenarioMachineDisplayNone)
}

// LocalMachineApps is every app a scenario may offer on a machine in the
// learner's browser: ids of the launcher of unkernel's desktop page. Only
// tools a lab may need, and only those that install from Debian alone, since
// the machine reaches nothing but our Debian mirror. Never games, browsers,
// media or agents. Not nginx: Debian's does not install on a machine without
// IPv6, which unkernel's kernel does not have.
var LocalMachineApps = []string{
	"nvim", "tmux", "go", "rust", "python",
	"postgres", "sqlite", "valkey",
	"htop", "mc", "thunar", "l3afpad", "galculator",
}
