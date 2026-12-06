package models

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"gorm.io/gorm"
)

// MachineTemplate is the machine a lab runs on: the image, its size and
// features, the setup script and what the learner's console looks like. A lab
// (Scenario) points at one; for now every lab owns its own.
type MachineTemplate struct {
	entityManagementModels.BaseModel
	InstanceType string `gorm:"type:varchar(255);not null" json:"instance_type"` // Incus image id
	Hostname     string `gorm:"type:varchar(63)" json:"hostname,omitempty"`
	// ShellPrompt is the PS1 the learner's login shell gets, written to
	// /etc/profile.d before the setup script runs. Empty leaves the image's
	// own prompt, which on a machine in the learner's browser is not Debian's.
	ShellPrompt      string `gorm:"type:text" json:"shell_prompt,omitempty" mapstructure:"shell_prompt"`
	OsType           string `gorm:"type:varchar(50)" json:"os_type,omitempty"` // deb, rpm, apk, pacman
	RequiredFeatures string `gorm:"type:text" json:"required_features,omitempty"`
	// BuildFeatures names session features attached only while the container is
	// provisioned, then removed. A scenario that installs packages needs the
	// network to build and never again; asking for it in RequiredFeatures buys a
	// whole session of egress and puts the scenario out of reach of every plan
	// that does not grant internet access.
	BuildFeatures string `gorm:"type:text" json:"build_features,omitempty" mapstructure:"build_features"`
	// SessionUser is the uid the learner's console runs as, when the scenario
	// needs one of its own. Nil means the distribution decides, which is root
	// for every image we ship.
	//
	// A scenario asks for this when its subject is the kernel refusing access:
	// root holds CAP_DAC_OVERRIDE, so it reads a mode-000 file and walks into a
	// mode-000 directory, and a mission about `chmod` is then a mission about
	// nothing. Pointer rather than int because 0 is a uid — a scenario that
	// says "root" and one that says nothing are different scenarios.
	SessionUser *int   `gorm:"" json:"session_user,omitempty" mapstructure:"session_user"`
	SetupScript string `gorm:"type:text" json:"setup_script,omitempty"`
	// MachineApps is the JSON array of the apps a run's machine in the
	// learner's browser offers to install, from LocalMachineApps, in the
	// launcher of unkernel's desktop (see MachineDisplay).
	MachineApps string `gorm:"type:text" json:"machine_apps,omitempty" mapstructure:"machine_apps"`
	// MachineDisplay says what a run's machine in the learner's browser shows:
	// one of the ScenarioMachineDisplay* values. MachineApps matter only on a
	// desktop; a terminal scenario keeps them and ignores them.
	MachineDisplay string `gorm:"type:varchar(20);default:'terminal'" json:"machine_display,omitempty" mapstructure:"machine_display"`
	// MachineBoot is the JSON object of the LocalMachineBoot keys this
	// scenario sets over the platform's boot defaults; empty sets none.
	MachineBoot string `gorm:"type:text" json:"machine_boot,omitempty" mapstructure:"machine_boot"`

	CompatibleInstanceTypes []ScenarioInstanceType `gorm:"foreignKey:MachineTemplateID" json:"compatible_instance_types,omitempty"`
}

func (t MachineTemplate) GetBaseModel() entityManagementModels.BaseModel {
	return t.BaseModel
}

func (t MachineTemplate) GetReferenceObject() string {
	return "MachineTemplate"
}

func (MachineTemplate) TableName() string {
	return "machine_templates"
}

// MachineTemplateColumns are the scenarios columns the machine template took
// over, under the same names. The old scenarios columns stay in the database,
// unread, as the rollback path.
var MachineTemplateColumns = []string{
	"instance_type", "os_type", "hostname", "shell_prompt", "session_user",
	"required_features", "build_features", "setup_script",
	"machine_apps", "machine_display", "machine_boot",
}

// TakeMachineTemplateUpdates moves the machine template's columns out of a
// scenario column update into a map of their own, and returns it.
func TakeMachineTemplateUpdates(updates map[string]any) map[string]any {
	machine := map[string]any{}
	for _, column := range MachineTemplateColumns {
		if value, ok := updates[column]; ok {
			machine[column] = value
			delete(updates, column)
		}
	}
	return machine
}

// UpdateScenarioTemplate writes machine column updates to the scenario's
// template. An update with machine columns for a scenario without a template
// fails: dropping it would leave the lab running the old machine.
func UpdateScenarioTemplate(tx *gorm.DB, scenario *Scenario, machine map[string]any) error {
	if len(machine) == 0 {
		return nil
	}
	if scenario.MachineTemplateID == nil {
		return fmt.Errorf("scenario %s: %w", scenario.ID, ErrMachineTemplateNotLoaded)
	}
	return tx.Model(&MachineTemplate{}).Where("id = ?", *scenario.MachineTemplateID).Updates(machine).Error
}

// GetRequiredFeatures parses the RequiredFeatures JSON array field
func (t MachineTemplate) GetRequiredFeatures() ([]string, error) {
	return parseJSONNames(t.RequiredFeatures, "required_features")
}

// GetFeaturesMap returns required features as a map[string]bool for composed sessions
func (t MachineTemplate) GetFeaturesMap() (map[string]bool, error) {
	return featureNamesToMap(t.GetRequiredFeatures())
}

// GetBuildFeatures parses the BuildFeatures JSON array field
func (t MachineTemplate) GetBuildFeatures() ([]string, error) {
	return parseJSONNames(t.BuildFeatures, "build_features")
}

// GetBuildFeaturesMap returns build-only features as a map[string]bool for
// composed sessions. These are attached to provision the container and taken
// away once it is built — see the build_features field.
func (t MachineTemplate) GetBuildFeaturesMap() (map[string]bool, error) {
	return featureNamesToMap(t.GetBuildFeatures())
}

// GetMachineApps parses the MachineApps JSON array. None means none.
func (t MachineTemplate) GetMachineApps() ([]string, error) {
	return parseJSONNames(t.MachineApps, "machine_apps")
}

// OffersMachineApps reports whether the template offers apps to install
// from the launcher. An unreadable list offers none.
func (t MachineTemplate) OffersMachineApps() bool {
	apps, err := t.GetMachineApps()
	return err == nil && len(apps) > 0
}

// NeedsDesktop says a run of the scenario shows unkernel's desktop, which
// the platform's desktop switch gates (LocalMachineDesktopEnabled).
func (t *MachineTemplate) NeedsDesktop() bool {
	return t.MachineDisplay == ScenarioMachineDisplayDesktop
}

// MachineProblems checks the template's machine fields: machine_apps,
// machine_display, machine_boot and shell_prompt. None when all are valid.
func (t MachineTemplate) MachineProblems() []SettingProblem {
	return collectSettingProblems([]SettingProblem{
		{"machine_apps", ScenarioMachineAppsProblem(t.MachineApps)},
		{"machine_display", ScenarioMachineDisplayProblem(t.MachineDisplay)},
		{"machine_boot", ScenarioMachineBootProblem(t.MachineBoot)},
		{"shell_prompt", ScenarioShellPromptProblem(t.ShellPrompt)},
	})
}

// shellPromptEndings are the endings tt-backend's command recorder cuts a
// console line after (stripPrompt in tt-backend's command_extractor.go): keep
// both lists the same.
var shellPromptEndings = []string{"$ ", "# ", "> ", "% "}

// ScenarioShellPromptProblem says what is wrong with a shell prompt, "" when
// nothing is. Without one of the endings the recorder cuts, the prompt would
// be recorded as part of every command the learner types.
func ScenarioShellPromptProblem(prompt string) string {
	if prompt == "" || slices.ContainsFunc(shellPromptEndings, func(ending string) bool { return strings.HasSuffix(prompt, ending) }) {
		return ""
	}
	return `shell_prompt: end it with "$ ", "# ", "> " or "% ", which command recording needs to tell the prompt from the command`
}

func collectSettingProblems(checks []SettingProblem) []SettingProblem {
	var problems []SettingProblem
	for _, check := range checks {
		if check.Problem != "" {
			problems = append(problems, check)
		}
	}
	return problems
}

func parseJSONNames(raw, field string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return nil, fmt.Errorf("invalid %s format (must be JSON array): %w", field, err)
	}
	return names, nil
}

// ScenarioMachineAppsProblem says what is wrong with a scenario's
// machine_apps value, "" when nothing is.
func ScenarioMachineAppsProblem(machineApps string) string {
	apps, err := MachineTemplate{MachineApps: machineApps}.GetMachineApps()
	if err != nil {
		return err.Error()
	}
	for _, app := range apps {
		if !slices.Contains(LocalMachineApps, app) {
			return fmt.Sprintf("machine_apps: %q is not an app a scenario may offer", app)
		}
	}
	return ""
}
