package services

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/utils"
)

// KillerCoda index.json structures

// KillerCodaIndex represents the top-level structure of a KillerCoda-compatible index.json
type KillerCodaIndex struct {
	Title       string                `json:"title"`
	Description string                `json:"description"`
	Difficulty  string                `json:"difficulty"`
	// KillerCoda writes a duration for a person to read ("15 minutes"), and an
	// archive from there must keep importing. Ours writes the number, so no
	// rule has to guess what the author meant.
	Time        string                `json:"time"`
	TimeMinutes int                   `json:"time_minutes"`
	Intro       KillerCodaFile        `json:"intro"`
	Finish      KillerCodaFile        `json:"finish"`
	Details     KillerCodaDetails     `json:"details"`
	Backend     KillerCodaBackend     `json:"backend"`
	Extensions  *KillerCodaExtensions `json:"extensions,omitempty"`
}

// estimatedMinutes prefers the number over the prose. An archive carrying both
// was written by us, and the number is what we wrote; one carrying only prose
// came from KillerCoda, where reading it is the best that can be done.
func (index KillerCodaIndex) estimatedMinutes() int {
	if index.TimeMinutes > 0 {
		return index.TimeMinutes
	}
	return models.ParseLegacyEstimatedTime(index.Time)
}

// KillerCodaDetails holds the scenario structure (intro, steps, finish)
type KillerCodaDetails struct {
	Intro  KillerCodaFile    `json:"intro"`
	Steps  []KillerCodaStep  `json:"steps"`
	Finish KillerCodaFile    `json:"finish"`
	Assets *KillerCodaAssets `json:"assets,omitempty"`
}

// KillerCodaFile references a markdown file
type KillerCodaFile struct {
	Text       string `json:"text"`
	Background string `json:"background"` // path to background.sh (intro only)
	Foreground string `json:"foreground"` // path to foreground.sh (intro only)
}

// KillerCodaStep describes a single step with its associated files
type KillerCodaStep struct {
	Title      string `json:"title"`
	Text       string `json:"text"`       // path to text.md
	Verify     string `json:"verify"`     // path to verify.sh
	Background string `json:"background"` // path to background.sh
	Foreground string `json:"foreground"` // path to foreground.sh — imported and re-exported, never executed (see ScenarioStep.ForegroundScript)
	Hint       string `json:"hint"`       // OCF extension: path to hint.md
	HasFlag    *bool  `json:"has_flag"`   // OCF extension: per-step flag override (nil = use scenario default)
	FlagPath   string `json:"flag_path"`  // OCF extension: where to place flag in container
	// OCF extension: per-step banner rendered in the learner's terminal.
	// Effect name plus text; both must be set for anything to render.
	IntroEffect string `json:"intro_effect,omitempty"`
	IntroText   string `json:"intro_text,omitempty"`
	OutroEffect string `json:"outro_effect,omitempty"`
	OutroText   string `json:"outro_text,omitempty"`
	// OCF extension: provisioning budget for this step's background script.
	// 0 means "engine default"; anything above the async threshold moves the
	// step's setup off the advance request.
	BackgroundTimeoutSeconds int  `json:"background_timeout_seconds,omitempty"`
	BackgroundAsync          bool `json:"background_async,omitempty"`
	// OCF extension: leave this step out of the grade, whatever its type.
	Ungraded bool `json:"ungraded,omitempty"`
	// OCF extension: the lab machine the step's scripts run on (a topology
	// machine's name); absent is the main machine.
	Machine string `json:"machine,omitempty"`
}

// KillerCodaBackend describes the backend image to use
type KillerCodaBackend struct {
	ImageID string `json:"imageid"`
}

// KillerCodaExtensions holds optional platform extensions
type KillerCodaExtensions struct {
	OCF *KillerCodaOCF `json:"ocf,omitempty"`
}

// KillerCodaOCF holds OCF-specific configuration extensions
type KillerCodaOCF struct {
	Flags      bool `json:"flags"`
	CrashTraps bool `json:"crash_traps"`
	// CompatibleInstanceTypes names the distributions this scenario is built
	// for, most preferred first. Without it a scenario can only be matched on
	// os_type, which is a family ("some Debian") rather than an identity — the
	// reason a challenge written for a purpose-built image ran on the generic
	// one instead.
	CompatibleInstanceTypes []string `json:"compatible_instance_types,omitempty"`
	// RequiredFeatures names the session features the scenario cannot run
	// without — currently "network". The ocf-base Incus profile is NIC-less by
	// design, so a scenario whose setup script installs packages must ask for
	// network here or its apt-get resolves nothing and provisioning fails with
	// a bare exit 100.
	RequiredFeatures []string `json:"required_features,omitempty"`
	// BuildFeatures names features the scenario needs only while its container
	// is being provisioned — network, for a setup that installs packages. They
	// are removed once the build finishes, so a scenario can install what it
	// needs without granting the learner a session's worth of egress, and
	// without being locked out of every plan that has no internet access.
	BuildFeatures    []string `json:"build_features,omitempty"`
	// SessionUser is the uid the learner's console runs as. Absent leaves the
	// distribution's own, which is root: a scenario only names one when being
	// root would defeat what it teaches, as it does for file permissions. On a
	// re-import, absent keeps the scenario's current one.
	SessionUser      *int     `json:"session_user,omitempty"`
	// Hostname is the name the learner's terminal gets (it shows in the shell
	// prompt). Absent leaves the scenario's current hostname untouched, so a
	// re-import of an older index.json does not wipe one set through the API.
	Hostname *string `json:"hostname,omitempty"`
	// ShellPrompt is the learner's PS1 (models.Scenario.ShellPrompt). Absent
	// keeps on re-import, as for the hostname.
	ShellPrompt *string `json:"shell_prompt,omitempty"`
	// PortExposureAllowed lets learners publish a port of the lab at a public
	// URL, when their plan allows it too. Absent keeps the scenario's current
	// setting on re-import, as for SessionUser.
	PortExposureAllowed *bool `json:"port_exposure_allowed,omitempty"`
	// Kind is course or challenge (models.ScenarioKind*). Absent keeps on
	// re-import, and means course on a new scenario.
	Kind *string `json:"kind,omitempty"`
	// Tags are the keys of the platform's tags the lab carries, in order
	// (models.Scenario.TagKeys). Absent keeps on re-import, and means none on a
	// new scenario.
	Tags []string `json:"tags,omitempty"`
	// Subject is the former single subject, read as a one-tag list when Tags
	// is absent. Accepted for one release, until the lab repositories say tags.
	Subject *string `json:"subject,omitempty"`
	// AllowRewiring lets the learner of a lab run cut and restore its cables.
	// Absent keeps on re-import, as for PortExposureAllowed.
	AllowRewiring *bool `json:"allow_rewiring,omitempty"`
	// NeedsDesktop says the lab runs only where a desktop of it can be shown.
	// Absent keeps on re-import.
	NeedsDesktop *bool `json:"needs_desktop,omitempty"`
	// Machine is where runs of the scenario run. Absent keeps on re-import,
	// and means Incus on a new scenario.
	Machine *string `json:"machine,omitempty"`
	// MachineApps names the apps that machine offers to install
	// (models.LocalMachineApps). Absent keeps on re-import, and means none on
	// a new scenario.
	MachineApps []string `json:"machine_apps,omitempty"`
	// MachineDisplay is what that machine shows (models.ScenarioMachineDisplay*).
	// Absent keeps on re-import, and means a terminal on a new scenario.
	MachineDisplay *string `json:"machine_display,omitempty"`
	// MachineBoot is the boot keys that machine sets over the platform's
	// defaults, never append. Absent keeps on re-import.
	MachineBoot *models.LocalMachineBoot `json:"machine_boot,omitempty"`
	// MachineNetwork gives that machine the internet through the relays
	// (models.Scenario.MachineNetwork). Absent keeps on re-import.
	MachineNetwork *bool `json:"machine_network,omitempty"`
	// Ports are the main machine's network interfaces, as in the JSON file
	// (dto.SeedScenarioInput.Ports). Absent keeps on re-import.
	Ports []models.MachinePort `json:"ports,omitempty"`
	// Topology is the lab's network, as in the JSON file
	// (dto.SeedScenarioInput.Topology). Absent keeps on re-import.
	Topology *dto.SeedTopologyInput `json:"topology,omitempty"`
}

// topology is the index's topology block, nil when it has none.
func (index KillerCodaIndex) topology() *dto.SeedTopologyInput {
	if index.Extensions == nil || index.Extensions.OCF == nil {
		return nil
	}
	return index.Extensions.OCF.Topology
}

// KillerCodaAssets describes files to copy into the environment
type KillerCodaAssets struct {
	Host01 []KillerCodaAsset `json:"host01,omitempty"`
}

// KillerCodaAsset describes a single asset file
type KillerCodaAsset struct {
	File   string `json:"file"`
	Target string `json:"target"`
	Chmod  string `json:"chmod"`
}

// ScenarioImporterService handles importing scenarios from KillerCoda-compatible directories
type ScenarioImporterService struct {
	db *gorm.DB
}

// NewScenarioImporterService creates a new importer service
func NewScenarioImporterService(db *gorm.DB) *ScenarioImporterService {
	return &ScenarioImporterService{db: db}
}

// ImportFromDirectory parses a local directory containing a KillerCoda-format scenario.
// It reads index.json and all referenced files, creating a Scenario with Steps in the database.
// sourceType indicates the origin of the scenario (e.g. "builtin", "upload", "seed").
// If empty, it defaults to "builtin".
func (s *ScenarioImporterService) ImportFromDirectory(dirPath string, createdByID string, roles []string, orgID *uuid.UUID, sourceType string) (*models.Scenario, error) {
	if sourceType == "" {
		sourceType = "builtin"
	}
	indexPath := filepath.Join(dirPath, "index.json")
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read index.json: %w", err)
	}

	index, err := s.ParseIndexJSON(data)
	if err != nil {
		return nil, fmt.Errorf("failed to parse index.json: %w", err)
	}

	scenario, err := s.BuildScenarioFromIndex(index, dirPath, createdByID, orgID, sourceType)
	if err != nil {
		return nil, fmt.Errorf("failed to build scenario: %w", err)
	}
	if err := requireTopologyAllowed(s.db, createdByID, roles, orgID, index.topology()); err != nil {
		return nil, err
	}
	topology, err := putMainOnItsTemplate(s.db, scenario, index.topology())
	if err != nil {
		return nil, err
	}

	// Upsert: an import replaces the namesake it owns, and only that one.
	if existing, err := FindScenarioToReplace(s.db, scenario.Title, orgID); err == nil {
		// Update existing scenario
		scenario.FlagSecret = existing.FlagSecret // preserve flag secret
		machine := scenario.MainTemplate()

		err = s.db.Transaction(func(tx *gorm.DB) error {
			updates := map[string]any{
				"title":           scenario.Title,
				"description":     scenario.Description,
				"difficulty":      scenario.Difficulty,
				"estimated_time_minutes": scenario.EstimatedTimeMinutes,
				"instance_type":          machine.InstanceType,
				"required_features":      machine.RequiredFeatures,
				"flags_enabled":          scenario.FlagsEnabled,
				"allowed_flag_paths":     scenario.AllowedFlagPaths,
				"flag_secret":            scenario.FlagSecret,
				"crash_traps":            scenario.CrashTraps,
				"build_features":         machine.BuildFeatures,
				"intro_text":             scenario.IntroText,
				"finish_text":            scenario.FinishText,
				"setup_script":           machine.SetupScript,
			}
			// Only a declared hostname replaces the current one (see KillerCodaOCF.Hostname).
			if machine.Hostname != "" {
				updates["hostname"] = machine.Hostname
			}
			// Absent keeps, as for the hostname: an archive from KillerCoda, or
			// exported before these existed, does not reset the console settings.
			if ocf := index.Extensions; ocf != nil && ocf.OCF != nil {
				if ocf.OCF.SessionUser != nil {
					updates["session_user"] = machine.SessionUser
				}
				if ocf.OCF.ShellPrompt != nil {
					updates["shell_prompt"] = machine.ShellPrompt
				}
				if ocf.OCF.PortExposureAllowed != nil {
					updates["port_exposure_allowed"] = scenario.PortExposureAllowed
				}
				if ocf.OCF.Kind != nil {
					updates["kind"] = scenario.Kind
				}
				if _, declared := ocf.OCF.declaredTags(); declared {
					updates["tag_keys"] = encodedTags(scenario.TagKeys)
				}
				if ocf.OCF.AllowRewiring != nil {
					updates["allow_rewiring"] = scenario.AllowRewiring
				}
				if ocf.OCF.NeedsDesktop != nil {
					updates["needs_desktop"] = scenario.NeedsDesktop
				}
				if ocf.OCF.Machine != nil {
					updates["machine"] = scenario.Machine
				}
				if ocf.OCF.MachineApps != nil {
					updates["machine_apps"] = machine.MachineApps
				}
				if ocf.OCF.MachineDisplay != nil {
					updates["machine_display"] = machine.MachineDisplay
				}
				if ocf.OCF.MachineBoot != nil {
					updates["machine_boot"] = machine.MachineBoot
				}
				if ocf.OCF.MachineNetwork != nil {
					updates["machine_network"] = scenario.MachineNetwork
				}
				if ocf.OCF.Ports != nil {
					updates["ports"] = machine.Ports
				}
			}
			// The declared images go with the machine: the scenario-level
			// Updates below cannot carry them (they are rows, not columns).
			if err := rewriteFileMain(tx, &existing, scenario, models.TakeMachineTemplateUpdates(updates)); err != nil {
				return fmt.Errorf("failed to update scenario machine: %w", err)
			}
			if err := tx.Model(&existing).Updates(updates).Error; err != nil {
				return fmt.Errorf("failed to update scenario: %w", err)
			}

			// Delete old hints before steps (soft-delete won't cascade)
			if err := tx.Where("step_id IN (?)",
				tx.Model(&models.ScenarioStep{}).Select("id").Where("scenario_id = ?", existing.ID),
			).Delete(&models.ScenarioStepHint{}).Error; err != nil {
				return fmt.Errorf("failed to delete old hints: %w", err)
			}
			// Delete old quiz questions before steps (soft-delete won't cascade),
			// keeping the ids of those that are still the same question.
			if err := replaceQuestionsKeepingIDs(tx, existing.ID, scenario.Steps); err != nil {
				return err
			}
			// Delete old steps
			if err := tx.Where("scenario_id = ?", existing.ID).Delete(&models.ScenarioStep{}).Error; err != nil {
				return fmt.Errorf("failed to delete old steps: %w", err)
			}
			if err := deleteScenarioImages(tx, existing.ID); err != nil {
				return err
			}

			// Create new steps
			for i := range scenario.Steps {
				scenario.Steps[i].ScenarioID = existing.ID
				if err := tx.Create(&scenario.Steps[i]).Error; err != nil {
					return fmt.Errorf("failed to create step: %w", err)
				}
			}

			// Import images referenced in markdown content
			if err := importScenarioImages(tx, existing.ID, dirPath, index, scenario); err != nil {
				return err
			}

			return applyFileTopology(tx, &existing, topology)
		})
		if err != nil {
			return nil, err
		}

		// Reload
		if err := s.db.Preload("Machines.MachineTemplate").Preload("Steps", func(db *gorm.DB) *gorm.DB {
			return db.Order("\"order\" ASC")
		}).Preload("Steps.Hints", func(db *gorm.DB) *gorm.DB {
			return db.Order("level ASC")
		}).First(&existing, "id = ?", existing.ID).Error; err != nil {
			return nil, fmt.Errorf("failed to reload scenario: %w", err)
		}
		return &existing, nil
	}

	// Create new scenario
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(scenario).Error; err != nil {
			return fmt.Errorf("failed to save scenario: %w", err)
		}

		// Import images referenced in markdown content
		if err := importScenarioImages(tx, scenario.ID, dirPath, index, scenario); err != nil {
			return err
		}

		return applyFileTopology(tx, scenario, topology)
	})
	if err != nil {
		return nil, err
	}

	return scenario, nil
}

// ParseIndexJSON parses a KillerCoda index.json file and returns the structured data.
func (s *ScenarioImporterService) ParseIndexJSON(data []byte) (*KillerCodaIndex, error) {
	var index KillerCodaIndex
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	return &index, nil
}

// BuildScenarioFromIndex creates a Scenario model from parsed KillerCoda data.
// dirPath is used to read the referenced markdown and script files.
// sourceType indicates the origin of the scenario (e.g. "builtin", "upload", "seed").
func (s *ScenarioImporterService) BuildScenarioFromIndex(index *KillerCodaIndex, dirPath string, createdByID string, orgID *uuid.UUID, sourceType string) (*models.Scenario, error) {
	// Determine OCF extensions
	flagsEnabled := false
	crashTraps := false
	portExposureAllowed := false
	machineNetwork := false
	kind := models.ScenarioKindCourse
	var tags []string
	allowRewiring := false
	needsDesktop := false
	machine := models.ScenarioMachineIncus
	machineDisplay := models.ScenarioMachineDisplayTerminal
	var sessionUser *int
	var compatibleInstanceTypes []models.ScenarioInstanceType
	requiredFeatures := ""
	buildFeatures := ""
	machineApps := ""
	machineBoot := ""
	var ports []models.MachinePort
	hostname := ""
	shellPrompt := ""
	if index.Extensions != nil && index.Extensions.OCF != nil {
		shellPrompt = orDefault(index.Extensions.OCF.ShellPrompt, "")
		ports = index.Extensions.OCF.Ports
		if index.Extensions.OCF.Hostname != nil {
			hostname = *index.Extensions.OCF.Hostname
			if err := models.ValidateScenarioHostname(hostname); err != nil {
				return nil, &ScenarioContentError{Problems: []string{"extensions.ocf.hostname: " + err.Error()}}
			}
		}
		flagsEnabled = index.Extensions.OCF.Flags
		crashTraps = index.Extensions.OCF.CrashTraps
		portExposureAllowed = index.Extensions.OCF.PortExposureAllowed != nil && *index.Extensions.OCF.PortExposureAllowed
		machineNetwork = index.Extensions.OCF.MachineNetwork != nil && *index.Extensions.OCF.MachineNetwork
		kind = orDefault(index.Extensions.OCF.Kind, kind)
		tags, _ = index.Extensions.OCF.declaredTags()
		allowRewiring = index.Extensions.OCF.AllowRewiring != nil && *index.Extensions.OCF.AllowRewiring
		needsDesktop = index.Extensions.OCF.NeedsDesktop != nil && *index.Extensions.OCF.NeedsDesktop
		if index.Extensions.OCF.Machine != nil {
			machine = *index.Extensions.OCF.Machine
		}
		if index.Extensions.OCF.MachineDisplay != nil {
			machineDisplay = *index.Extensions.OCF.MachineDisplay
		}
		sessionUser = index.Extensions.OCF.SessionUser
		compatibleInstanceTypes = BuildCompatibleInstanceTypes(index.Extensions.OCF.CompatibleInstanceTypes)

		var featErr error
		requiredFeatures, featErr = EncodeNameList(index.Extensions.OCF.RequiredFeatures)
		if featErr != nil {
			return nil, featErr
		}

		buildFeatures, featErr = EncodeNameList(index.Extensions.OCF.BuildFeatures)
		if featErr != nil {
			return nil, featErr
		}

		machineApps, featErr = EncodeNameList(index.Extensions.OCF.MachineApps)
		if featErr != nil {
			return nil, featErr
		}

		machineBoot, featErr = models.EncodeScenarioMachineBoot(index.Extensions.OCF.MachineBoot)
		if featErr != nil {
			return nil, featErr
		}
	}

	// Read intro and finish markdown (support both details-level and top-level locations)
	introFile := index.Details.Intro.Text
	if introFile == "" {
		introFile = index.Intro.Text
	}
	finishFile := index.Details.Finish.Text
	if finishFile == "" {
		finishFile = index.Finish.Text
	}
	introText := readFileContent(dirPath, introFile)
	finishText := readFileContent(dirPath, finishFile)

	// Read global background/foreground scripts (KillerCoda intro-level scripts)
	setupScript := readFileContent(dirPath, index.Details.Intro.Background)
	if setupScript == "" {
		setupScript = readFileContent(dirPath, index.Intro.Background)
	}

	scenario := &models.Scenario{
		Name:                 utils.GenerateSlug(index.Title),
		Title:                index.Title,
		Description:          index.Description,
		Difficulty:           index.Difficulty,
		EstimatedTimeMinutes: index.estimatedMinutes(),
		SourceType:           sourceType,
		FlagsEnabled:         flagsEnabled,
		CrashTraps:           crashTraps,
		PortExposureAllowed:  portExposureAllowed,
		AllowRewiring:        allowRewiring,
		NeedsDesktop:         needsDesktop,
		Machine:              machine,
		Kind:                 kind,
		TagKeys:              tags,
		MachineNetwork:       machineNetwork,
		IntroText:            introText,
		FinishText:           finishText,
		CreatedByID:          createdByID,
		OrganizationID:       orgID,
		Machines: models.MainMachineOn(&models.MachineTemplate{
			InstanceType:            index.Backend.ImageID,
			RequiredFeatures:        requiredFeatures,
			BuildFeatures:           buildFeatures,
			MachineApps:             machineApps,
			MachineDisplay:          machineDisplay,
			MachineBoot:             machineBoot,
			Ports:                   ports,
			SessionUser:             sessionUser,
			Hostname:                hostname,
			ShellPrompt:             shellPrompt,
			SetupScript:             setupScript,
			CompatibleInstanceTypes: compatibleInstanceTypes,
		}),
	}

	// Build steps
	steps := make([]models.ScenarioStep, 0, len(index.Details.Steps))
	for i, kcStep := range index.Details.Steps {
		// Per-step has_flag override: if specified, use it; otherwise fall back to scenario-level flagsEnabled
		stepHasFlag := flagsEnabled
		if kcStep.HasFlag != nil {
			stepHasFlag = *kcStep.HasFlag
		}

		step := models.ScenarioStep{
			Order:                    i,
			Title:                    kcStep.Title,
			TextContent:              readFileContent(dirPath, kcStep.Text),
			HintContent:              readFileContent(dirPath, kcStep.Hint),
			VerifyScript:             readFileContent(dirPath, kcStep.Verify),
			BackgroundScript:         readFileContent(dirPath, kcStep.Background),
			ForegroundScript:         readFileContent(dirPath, kcStep.Foreground),
			IntroEffect:              kcStep.IntroEffect,
			IntroText:                kcStep.IntroText,
			OutroEffect:              kcStep.OutroEffect,
			OutroText:                kcStep.OutroText,
			BackgroundTimeoutSeconds: kcStep.BackgroundTimeoutSeconds,
			BackgroundAsync:          kcStep.BackgroundAsync,
			Ungraded:                 kcStep.Ungraded,
			HasFlag:                  stepHasFlag,
			FlagPath:                 kcStep.FlagPath,
			Machine:                  kcStep.Machine,
		}

		step.Hints = BuildStepHints(step.HintContent)

		// Apply step extensions sidecar (extensions.json) if present — overrides step_type
		// and adds quiz questions without changing the KillerCoda index.json schema.
		stepDir := stepDirFor(kcStep, i)
		if sidecar, err := readStepExtensions(dirPath, stepDir); err != nil {
			return nil, &ScenarioContentError{Problems: []string{fmt.Sprintf("%s/extensions.json: %v", stepDir, err)}}
		} else if sidecar != nil {
			step.StepType = sidecar.StepType
			step.ShowImmediateFeedback = sidecar.ShowImmediateFeedback
			step.ShowTerminal = sidecar.ShowTerminal
			step.QuizScoringMode = sidecar.QuizScoringMode
			step.QuizWrongPenalty = sidecar.QuizWrongPenalty
			if len(sidecar.Questions) > 0 {
				questions := make([]models.ScenarioStepQuestion, len(sidecar.Questions))
				for j, q := range sidecar.Questions {
					questions[j] = models.ScenarioStepQuestion{
						Order:         q.Order,
						QuestionText:  q.QuestionText,
						QuestionType:  q.QuestionType,
						Options:       q.Options,
						CorrectAnswer: q.CorrectAnswer,
						Explanation:   q.Explanation,
						Points:        q.Points,
						OptionPoints:  q.OptionPoints,
					}
				}
				step.Questions = questions
			}
		}
		// index.json has no step_type, so the type comes from the sidecar or,
		// failing that, from has_flag. Resolved here rather than left to
		// BeforeSave because callers read the built steps before they are saved.
		step.StepType, step.HasFlag = models.NormalizeFlagStep(step.StepType, step.HasFlag)

		steps = append(steps, step)
	}

	// Sort steps by order for consistency
	sort.Slice(steps, func(i, j int) bool {
		return steps[i].Order < steps[j].Order
	})

	scenario.Steps = steps

	problems := append(ScenarioContentProblems(scenario), topologyContentProblems(scenario.MainTemplate(), index.topology())...)
	tagsProblems, err := labTagsContentProblems(s.db, scenario.TagKeys)
	if err != nil {
		return nil, err
	}
	if err := contentErrorOrNil(append(problems, tagsProblems...)); err != nil {
		return nil, err
	}
	return scenario, nil
}

// declaredTags are the tags the index names, and whether it names any: its
// tags, else its former single subject as a one-tag list.
func (o *KillerCodaOCF) declaredTags() ([]string, bool) {
	if o.Tags != nil {
		return o.Tags, true
	}
	if o.Subject != nil && *o.Subject != "" {
		return []string{*o.Subject}, true
	}
	return nil, false
}

// stepExtensions mirrors the per-step extension data written to step{N}/extensions.json
// by the export service. It carries extension fields that don't fit the legacy
// KillerCoda index.json schema. The exporter and importer share this type so the
// on-disk JSON shape is symmetric.
type stepExtensions struct {
	StepType              string                   `json:"step_type,omitempty"`
	ShowImmediateFeedback bool                     `json:"show_immediate_feedback,omitempty"`
	ShowTerminal          bool                     `json:"show_terminal,omitempty"`
	QuizScoringMode       string                   `json:"quiz_scoring_mode,omitempty"`
	QuizWrongPenalty      *float64                 `json:"quiz_wrong_penalty,omitempty"`
	Questions             []stepExtensionsQuestion `json:"questions,omitempty"`
}

// stepExtensionsQuestion is the on-disk shape of a quiz question inside extensions.json.
type stepExtensionsQuestion struct {
	Order         int    `json:"order"`
	QuestionText  string `json:"question_text"`
	QuestionType  string `json:"question_type"`
	Options       string `json:"options,omitempty"`
	CorrectAnswer string `json:"correct_answer,omitempty"`
	Explanation   string `json:"explanation,omitempty"`
	Points        int    `json:"points,omitempty"`
	OptionPoints  string `json:"option_points,omitempty"`
}

// stepDirFor resolves the directory holding a step's sidecar files.
//
// The authored layout is the source of truth, read off whichever file path the
// step already declares: the step{N} convention this used to assume is 1-based,
// while scenarios written against a 0-based level numbering ship step0..stepN
// and had their sidecars silently read from the neighbouring step's directory.
// The index-derived name stays as the fallback for steps that declare no paths.
//
// ocf-challenges' seed-scenario.sh resolves step directories the same way
// (step_dir); change both together.
func stepDirFor(kcStep KillerCodaStep, index int) string {
	for _, declared := range []string{kcStep.Text, kcStep.Verify, kcStep.Background, kcStep.Foreground, kcStep.Hint} {
		if declared == "" {
			continue
		}
		// index.json paths are always slash-separated, whatever the host OS.
		if dir := path.Dir(declared); dir != "." && dir != "/" && dir != ".." {
			return dir
		}
	}
	return fmt.Sprintf("step%d", index+1)
}

// readStepExtensions attempts to read step{N}/extensions.json from dirPath. Returns
// (nil, nil) when the file is absent (legacy KillerCoda archive — not an error),
// (nil, err) when the file exists but cannot be parsed, and (sidecar, nil) when
// it parses successfully. Path traversal is prevented via the same scheme as
// readFileContent.
func readStepExtensions(dirPath string, stepDir string) (*stepExtensions, error) {
	const maxSidecarBytes int64 = 5 * 1024 * 1024
	relPath := filepath.Join(stepDir, "extensions.json")
	fullPath := filepath.Join(dirPath, relPath)
	cleanPath := filepath.Clean(fullPath)
	cleanDir := filepath.Clean(dirPath)
	if !strings.HasPrefix(cleanPath, cleanDir+string(filepath.Separator)) && cleanPath != cleanDir {
		return nil, nil
	}
	info, err := os.Stat(cleanPath)
	if err != nil {
		// Missing → legacy archive, soft no-op
		return nil, nil
	}
	if info.Size() > maxSidecarBytes {
		return nil, fmt.Errorf("extensions.json exceeds %d bytes", maxSidecarBytes)
	}
	data, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read extensions.json: %w", err)
	}
	var sidecar stepExtensions
	if err := json.Unmarshal(data, &sidecar); err != nil {
		return nil, fmt.Errorf("invalid extensions.json: %w", err)
	}
	// A sidecar that declares no step_type is left blank on purpose: the caller
	// runs it through models.NormalizeFlagStep, which decides it from has_flag.
	return &sidecar, nil
}

// FindScenarioToReplace finds the scenario an import of this name replaces:
// same name, same owner exactly — the organization, or the platform when orgID
// is nil. The one upsert key: the importers and the import routes'
// authorization (mayImportOver) all ask it. Without the platform half, an admin's platform import overwrote an
// organization's scenario that happened to share its title.
func FindScenarioToReplace(db *gorm.DB, title string, orgID *uuid.UUID) (models.Scenario, error) {
	var existing models.Scenario
	// A lab imported before slugs kept accented letters carries its old
	// slug: it is still the one this title replaces. The current slug wins
	// when both exist.
	name := utils.GenerateSlug(title)
	query := db.Where("name IN ?", []string{name, utils.LegacySlug(title)}).
		Order(clause.OrderBy{Expression: clause.Expr{SQL: "name = ? DESC", Vars: []any{name}}})
	if orgID != nil {
		query = query.Where("organization_id = ?", *orgID)
	} else {
		query = query.Where("organization_id IS NULL")
	}
	err := query.First(&existing).Error
	return existing, err
}

// deleteScenarioImages removes the images a previous import stored for the
// scenario; the import writing the new content imports its images afresh.
func deleteScenarioImages(tx *gorm.DB, scenarioID uuid.UUID) error {
	if err := tx.Where("scenario_id = ? AND content_type = ?", scenarioID, "image").
		Delete(&models.ProjectFile{}).Error; err != nil {
		return fmt.Errorf("failed to delete old images: %w", err)
	}
	return nil
}

// readFileContent reads a file relative to dirPath, returning empty string if the file
// doesn't exist or the path is empty. It includes path traversal protection to ensure
// the resolved path stays within dirPath.
func readFileContent(dirPath string, relPath string) string {
	if relPath == "" {
		return ""
	}
	// Sanitize: resolve the full path and ensure it stays within dirPath
	fullPath := filepath.Join(dirPath, relPath)
	cleanPath := filepath.Clean(fullPath)
	cleanDir := filepath.Clean(dirPath)
	if !strings.HasPrefix(cleanPath, cleanDir+string(filepath.Separator)) && cleanPath != cleanDir {
		return ""
	}
	data, err := os.ReadFile(cleanPath)
	if err != nil {
		return ""
	}
	return string(data)
}

// readBinaryFileBase64 reads a binary file and returns its content as base64.
// Returns empty string if the file doesn't exist or can't be read.
func readBinaryFileBase64(dirPath string, relPath string) (string, int64) {
	if relPath == "" {
		return "", 0
	}
	fullPath := filepath.Join(dirPath, relPath)
	cleanPath := filepath.Clean(fullPath)
	cleanDir := filepath.Clean(dirPath)
	if !strings.HasPrefix(cleanPath, cleanDir+string(filepath.Separator)) && cleanPath != cleanDir {
		return "", 0
	}
	data, err := os.ReadFile(cleanPath)
	if err != nil {
		return "", 0
	}
	return base64.StdEncoding.EncodeToString(data), int64(len(data))
}

// imageRefRegex matches markdown image references: ![alt](path)
var imageRefRegex = regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)`)

// imageExtensions lists file extensions treated as images
var imageExtensions = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
	".svg": true, ".webp": true, ".ico": true, ".bmp": true,
}

// ExtractLocalImagePaths finds all local image paths referenced in markdown.
// Skips external URLs (http://, https://) and data URIs.
func ExtractLocalImagePaths(markdown string) []string {
	matches := imageRefRegex.FindAllStringSubmatch(markdown, -1)
	seen := make(map[string]bool)
	var paths []string
	for _, m := range matches {
		path := m[1]
		// Skip external URLs and data URIs
		if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "data:") {
			continue
		}
		// Check file extension
		ext := strings.ToLower(filepath.Ext(path))
		if !imageExtensions[ext] {
			continue
		}
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	return paths
}

// importScenarioImages scans all markdown content for image references,
// reads the image files from the directory, and creates ProjectFile records.
func importScenarioImages(tx *gorm.DB, scenarioID uuid.UUID, dirPath string, index *KillerCodaIndex, srcScenario *models.Scenario) error {
	// Collect (markdownContent, markdownFileDir) pairs to scan for images
	type mdSource struct {
		content string
		dir     string // directory the markdown file lives in, relative to dirPath
	}

	var sources []mdSource

	// Scenario-level markdown
	if srcScenario.IntroText != "" {
		sources = append(sources, mdSource{srcScenario.IntroText, ""})
	}
	if srcScenario.FinishText != "" {
		sources = append(sources, mdSource{srcScenario.FinishText, ""})
	}

	// Step-level markdown
	for i, step := range srcScenario.Steps {
		stepDir := fmt.Sprintf("step%d", i+1)
		// Use KillerCoda path to determine the actual step directory
		if i < len(index.Details.Steps) && index.Details.Steps[i].Text != "" {
			stepDir = filepath.Dir(index.Details.Steps[i].Text)
		}
		if step.TextContent != "" {
			sources = append(sources, mdSource{step.TextContent, stepDir})
		}
		if step.HintContent != "" {
			sources = append(sources, mdSource{step.HintContent, stepDir})
		}
	}

	// Extract all unique image paths (resolved to scenario root)
	seen := make(map[string]bool)
	for _, src := range sources {
		localPaths := ExtractLocalImagePaths(src.content)
		for _, imgPath := range localPaths {
			// Resolve relative to the markdown file's directory
			resolved := filepath.Join(src.dir, imgPath)
			resolved = filepath.Clean(resolved)
			if !seen[resolved] {
				seen[resolved] = true
			}
		}
	}

	// Import each image (skip files over 5MB to protect database from bloat)
	const maxImageBytes int64 = 5 * 1024 * 1024
	for relPath := range seen {
		content, sizeBytes := readBinaryFileBase64(dirPath, relPath)
		if content == "" {
			continue // Image file not found in directory
		}
		if sizeBytes > maxImageBytes {
			continue // Skip oversized images
		}

		ext := strings.ToLower(filepath.Ext(relPath))
		mimeType := mime.TypeByExtension(ext)
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}

		file := models.ProjectFile{
			Name:        filepath.Base(relPath),
			RelPath:     relPath,
			ContentType: "image",
			MimeType:    mimeType,
			Content:     content,
			StorageType: "database",
			SizeBytes:   sizeBytes,
			ScenarioID:  &scenarioID,
		}
		if err := tx.Create(&file).Error; err != nil {
			return fmt.Errorf("failed to create image ProjectFile %s: %w", relPath, err)
		}
	}

	return nil
}

