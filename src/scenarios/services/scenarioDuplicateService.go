package services

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/utils"
)

// ScenarioDuplicateService handles deep-copying a scenario with all relations
type ScenarioDuplicateService struct {
	db *gorm.DB
}

// NewScenarioDuplicateService creates a new duplicate service
func NewScenarioDuplicateService(db *gorm.DB) *ScenarioDuplicateService {
	return &ScenarioDuplicateService{db: db}
}

// DuplicateScenario creates a deep copy of the source scenario including Steps,
// Hints, quiz Questions, CompatibleInstanceTypes, the ProjectFiles linked to it
// (its images), and its network: machines, switches and cables. The network
// is held to the import's rules for the duplicating user in the target
// organization (requireNetworkAllowed): roles let an administrator past the
// plan's cap, never past the platform switch.
//
// Translations (scenario and step, with their source hashes) and the lexicon
// are copied too: a duplicate of a bilingual scenario stays bilingual.
//
// NOT duplicated: ScenarioAssignments, ScenarioSessions, Flags, StepProgress.
//
// Step fields are copied field by field, which makes an omission silent — the
// copy saves cleanly and nothing fails. Adding a column to ScenarioStep means
// adding it to copyStepInto too; TestDuplicateScenario_StepsAreFieldCompleteAgainstSource
// compares every field by reflection so a forgotten one fails a test instead of
// shipping.
func (s *ScenarioDuplicateService) DuplicateScenario(sourceID uuid.UUID, userID string, roles []string, orgID *uuid.UUID) (*models.Scenario, error) {
	// Load source scenario with all relations
	var source models.Scenario
	if err := s.db.
		Preload("Steps", func(db *gorm.DB) *gorm.DB {
			return db.Order("\"order\" ASC")
		}).
		Preload("Steps.Hints", func(db *gorm.DB) *gorm.DB {
			return db.Order("level ASC")
		}).
		Preload("Steps.Questions", func(db *gorm.DB) *gorm.DB {
			return db.Order("\"order\" ASC")
		}).
		Preload("Machines.MachineTemplate.CompatibleInstanceTypes").
		Preload("Switches").Preload("Cables").
		First(&source, "id = ?", sourceID).Error; err != nil {
		return nil, fmt.Errorf("scenario not found: %w", err)
	}
	sourceMachine, err := source.Template()
	if err != nil {
		return nil, err
	}
	hasNetwork := len(source.Switches) > 0 || len(source.Cables) > 0
	if err := requireNetworkAllowed(s.db, userID, roles, orgID, len(source.Machines), hasNetwork); err != nil {
		return nil, err
	}

	var sourceFiles []models.ProjectFile
	if err := s.db.Where("scenario_id = ?", sourceID).Find(&sourceFiles).Error; err != nil {
		return nil, fmt.Errorf("failed to load project files: %w", err)
	}

	var newScenario *models.Scenario
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// 1. Create new scenario (copy fields, new ID)
		// Generate a short random suffix to ensure unique slug on repeated duplication
		suffixBytes := make([]byte, 3)
		rand.Read(suffixBytes)
		slugSuffix := hex.EncodeToString(suffixBytes) // 6 hex chars

		newScenario = &models.Scenario{
			Name:                 utils.GenerateSlug(source.Title+" Copy") + "-" + slugSuffix,
			Title:                source.Title + " (Copy)",
			Description:          source.Description,
			Difficulty:           source.Difficulty,
			EstimatedTimeMinutes: source.EstimatedTimeMinutes,
			SourceType:           source.SourceType,
			GitRepository:        source.GitRepository,
			GitBranch:            source.GitBranch,
			SourcePath:           source.SourcePath,
			FlagsEnabled:         source.FlagsEnabled,
			AllowedFlagPaths:     source.AllowedFlagPaths,
			// No FlagSecret: the copy must not share the source's flags; it
			// gets its own at its first run (ensureFlagSecret).
			CrashTraps:     source.CrashTraps,
			PortExposureAllowed: source.PortExposureAllowed,
			Machine:             source.Machine,
			Kind:                source.Kind,
			MachineNetwork:      source.MachineNetwork,
			Objectives:          source.Objectives,
			Prerequisites:       source.Prerequisites,
			IntroText:           source.IntroText,
			FinishText:          source.FinishText,
			DefaultLocale:       source.DefaultLocale,
			Locales:             source.Locales,
			CreatedByID:         userID,
			OrganizationID:      orgID,
			IsPublic:            source.IsPublic,
		}
		newScenario.Machines = copyLabMachines(newScenario, source.Machines, sourceMachine)

		if err := tx.Create(newScenario).Error; err != nil {
			return fmt.Errorf("failed to create duplicate scenario: %w", err)
		}
		if err := copyLabNetwork(tx, &source, newScenario); err != nil {
			return err
		}

		// 2. Copy ProjectFiles
		// NOTE: StorageRef is shallow-copied. If S3-backed storage is introduced,
		// duplication must either copy the S3 object or implement reference counting
		// to prevent a delete of one copy from breaking the other's reference.
		for _, srcFile := range sourceFiles {
			newFile := models.ProjectFile{
				Name:        srcFile.Name,
				RelPath:     srcFile.RelPath,
				ContentType: srcFile.ContentType,
				MimeType:    srcFile.MimeType,
				Content:     srcFile.Content,
				StorageType: srcFile.StorageType,
				StorageRef:  srcFile.StorageRef,
				SizeBytes:   srcFile.SizeBytes,
				ScenarioID:  &newScenario.ID,
			}
			if err := tx.Create(&newFile).Error; err != nil {
				return fmt.Errorf("failed to create project file copy: %w", err)
			}
		}

		// 3. Copy Steps, with their hints, quiz questions and translations
		for _, srcStep := range source.Steps {
			if _, err := copyStepInto(tx, srcStep, newScenario.ID, srcStep.Order); err != nil {
				return err
			}
		}
		if err := copyScenarioTranslations(tx, source.ID, newScenario.ID); err != nil {
			return err
		}
		if err := copyLexicon(tx, source.ID, newScenario.ID); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	// Reload the new scenario with all relations
	var result models.Scenario
	if err := s.db.
		Preload("Steps", func(db *gorm.DB) *gorm.DB {
			return db.Order("\"order\" ASC")
		}).
		Preload("Steps.Hints", func(db *gorm.DB) *gorm.DB {
			return db.Order("level ASC")
		}).
		Preload("Steps.Questions", func(db *gorm.DB) *gorm.DB {
			return db.Order("\"order\" ASC")
		}).
		Preload("Machines.MachineTemplate.CompatibleInstanceTypes").
		First(&result, "id = ?", newScenario.ID).Error; err != nil {
		return nil, fmt.Errorf("failed to reload duplicated scenario: %w", err)
	}

	return &result, nil
}

// copyLabMachines are the source lab's machines for its copy. The main one
// runs on a copy of the source's template, images included
// (duplicateMachine), and so does every machine on a template of the source
// lab's own (LabOwned), or one the copy's organization may not run on
// (UsableIn), named after the copy: editing one lab's machine leaves the
// other's alone. The others run on the templates they were picked from.
func copyLabMachines(copied *models.Scenario, machines []models.ScenarioMachine, mainTemplate *models.MachineTemplate) []models.ScenarioMachine {
	copies := make([]models.ScenarioMachine, 0, len(machines))
	for _, machine := range machines {
		machineCopy := models.ScenarioMachine{Name: machine.Name, Order: machine.Order, X: machine.X, Y: machine.Y,
			MachineTemplateID: machine.MachineTemplateID}
		switch {
		case machine.Order == models.MainMachineOrder:
			machineCopy.MachineTemplateID = uuid.Nil
			machineCopy.MachineTemplate = duplicateMachine(mainTemplate)
		case machine.Order != models.MainMachineOrder && machine.MachineTemplate != nil &&
			(machine.MachineTemplate.LabOwned || !machine.MachineTemplate.UsableIn(copied.OrganizationID)):
			machineCopy.MachineTemplateID = uuid.Nil
			machineCopy.MachineTemplate = duplicateMachine(machine.MachineTemplate)
			machineCopy.MachineTemplate.TakeLabMachineIdentity(copied, machine.Name)
		}
		copies = append(copies, machineCopy)
	}
	return copies
}

// copyLabNetwork copies the source lab's switches and cables into its copy,
// each cable plugging the copy's machine (matched by its order) into the
// copy's switch.
func copyLabNetwork(tx *gorm.DB, source, copied *models.Scenario) error {
	copiedSwitch, err := copyLabSwitches(tx, source.Switches, copied.ID)
	if err != nil {
		return err
	}
	copiedMachine := copiedMachineIDs(source.Machines, copied.Machines)
	for _, cable := range source.Cables {
		cableCopy := models.ScenarioCable{ScenarioID: copied.ID, MachineID: copiedMachine[cable.MachineID], Port: cable.Port,
			SwitchID: copiedSwitch[cable.SwitchID], Vlan: cable.Vlan, TaggedVlans: slices.Clone(cable.TaggedVlans)}
		if err := tx.Create(&cableCopy).Error; err != nil {
			return fmt.Errorf("failed to copy cable: %w", err)
		}
	}
	return nil
}

// copyLabSwitches creates copies of switches in the lab labID and maps each
// source switch to its copy.
func copyLabSwitches(tx *gorm.DB, switches []models.ScenarioSwitch, labID uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	copies := make(map[uuid.UUID]uuid.UUID, len(switches))
	for _, sw := range switches {
		switchCopy := models.ScenarioSwitch{ScenarioID: labID, Name: sw.Name, Kind: sw.Kind, X: sw.X, Y: sw.Y}
		if err := tx.Create(&switchCopy).Error; err != nil {
			return nil, fmt.Errorf("failed to copy switch %s: %w", sw.Name, err)
		}
		copies[sw.ID] = switchCopy.ID
	}
	return copies, nil
}

// copiedMachineIDs maps each source machine to its copy, the machine of the
// same order: order is unique in a lab.
func copiedMachineIDs(sources, copies []models.ScenarioMachine) map[uuid.UUID]uuid.UUID {
	copyByOrder := make(map[int]uuid.UUID, len(copies))
	for _, machine := range copies {
		copyByOrder[machine.Order] = machine.ID
	}
	ids := make(map[uuid.UUID]uuid.UUID, len(sources))
	for _, machine := range sources {
		ids[machine.ID] = copyByOrder[machine.Order]
	}
	return ids
}

// copyStepInto writes a copy of src, with its hint rows and quiz questions
// (src must have them loaded) and its translations, as the step at order in
// scenarioID. Shared by
// DuplicateScenario and CopySteps, so one field list serves both.
func copyStepInto(tx *gorm.DB, src models.ScenarioStep, scenarioID uuid.UUID, order int) (models.ScenarioStep, error) {
	step := models.ScenarioStep{
		ScenarioID:               scenarioID,
		Order:                    order,
		Title:                    src.Title,
		StepType:                 src.StepType,
		Machine:                  src.Machine,
		ShowImmediateFeedback:    src.ShowImmediateFeedback,
		QuizScoringMode:          src.QuizScoringMode,
		QuizWrongPenalty:         src.QuizWrongPenalty,
		Ungraded:                 src.Ungraded,
		ShowTerminal:             src.ShowTerminal,
		TextContent:              src.TextContent,
		HintContent:              src.HintContent,
		VerifyScript:             src.VerifyScript,
		BackgroundScript:         src.BackgroundScript,
		ForegroundScript:         src.ForegroundScript,
		BackgroundTimeoutSeconds: src.BackgroundTimeoutSeconds,
		BackgroundAsync:          src.BackgroundAsync,
		IntroEffect:              src.IntroEffect,
		IntroText:                src.IntroText,
		OutroEffect:              src.OutroEffect,
		OutroText:                src.OutroText,
		HasFlag:                  src.HasFlag,
		FlagPath:                 src.FlagPath,
		FlagLevel:                src.FlagLevel,
	}
	if err := tx.Create(&step).Error; err != nil {
		return step, fmt.Errorf("failed to create step copy: %w", err)
	}

	for _, srcHint := range src.Hints {
		hint := models.ScenarioStepHint{StepID: step.ID, Level: srcHint.Level, Content: srcHint.Content}
		if err := tx.Create(&hint).Error; err != nil {
			return step, fmt.Errorf("failed to create hint copy: %w", err)
		}
	}

	// Without its questions a copied quiz step renders as an exam with nothing in it.
	for _, srcQuestion := range src.Questions {
		question := models.ScenarioStepQuestion{
			StepID:        step.ID,
			Order:         srcQuestion.Order,
			QuestionText:  srcQuestion.QuestionText,
			QuestionType:  srcQuestion.QuestionType,
			Options:       srcQuestion.Options,
			CorrectAnswer: srcQuestion.CorrectAnswer,
			Explanation:   srcQuestion.Explanation,
			Points:        srcQuestion.Points,
			OptionPoints:  srcQuestion.OptionPoints,
		}
		if err := tx.Create(&question).Error; err != nil {
			return step, fmt.Errorf("failed to create question copy: %w", err)
		}
	}
	return step, copyStepTranslations(tx, src.ID, step.ID)
}

// copyStepTranslations copies a step's translations with their SourceHash, so
// the copy reports them current exactly when the source did.
func copyStepTranslations(tx *gorm.DB, sourceStepID, targetStepID uuid.UUID) error {
	var translations []models.ScenarioStepTranslation
	if err := tx.Where("step_id = ?", sourceStepID).Find(&translations).Error; err != nil {
		return fmt.Errorf("load translations of step %s: %w", sourceStepID, err)
	}
	for _, src := range translations {
		translation := models.ScenarioStepTranslation{
			StepID:      targetStepID,
			Locale:      src.Locale,
			Title:       src.Title,
			TextContent: src.TextContent,
			HintContent: src.HintContent,
			IntroText:   src.IntroText,
			OutroText:   src.OutroText,
			SourceHash:  src.SourceHash,
		}
		if err := tx.Create(&translation).Error; err != nil {
			return fmt.Errorf("copy %s translation of step %s: %w", src.Locale, sourceStepID, err)
		}
	}
	return nil
}

func copyScenarioTranslations(tx *gorm.DB, sourceID, targetID uuid.UUID) error {
	var translations []models.ScenarioTranslation
	if err := tx.Where("scenario_id = ?", sourceID).Find(&translations).Error; err != nil {
		return fmt.Errorf("load scenario translations: %w", err)
	}
	for _, src := range translations {
		translation := models.ScenarioTranslation{
			ScenarioID:    targetID,
			Locale:        src.Locale,
			Title:         src.Title,
			Description:   src.Description,
			Objectives:    src.Objectives,
			Prerequisites: src.Prerequisites,
			IntroText:     src.IntroText,
			FinishText:    src.FinishText,
		}
		if err := tx.Create(&translation).Error; err != nil {
			return fmt.Errorf("copy %s scenario translation: %w", src.Locale, err)
		}
	}
	return nil
}

// copyLexicon copies the world vocabulary the scenario's scripts name things
// with. Entries refer to their parent by key, so the tree needs no remapping.
func copyLexicon(tx *gorm.DB, sourceID, targetID uuid.UUID) error {
	var entries []models.ScenarioLexiconEntry
	if err := tx.Preload("Names").Where("scenario_id = ?", sourceID).Find(&entries).Error; err != nil {
		return fmt.Errorf("load lexicon: %w", err)
	}
	for _, src := range entries {
		entry := models.ScenarioLexiconEntry{
			ScenarioID: targetID,
			Key:        src.Key,
			ParentKey:  src.ParentKey,
			Kind:       src.Kind,
			Position:   src.Position,
		}
		for _, name := range src.Names {
			entry.Names = append(entry.Names, models.ScenarioLexiconName{Locale: name.Locale, Name: name.Name})
		}
		if err := tx.Create(&entry).Error; err != nil {
			return fmt.Errorf("copy lexicon entry %s: %w", src.Key, err)
		}
	}
	return nil
}

// duplicateMachine is the source's machine with copies of its images, which
// the duplicate's creation marks as added by the duplicate
// (Scenario.BeforeCreate).
func duplicateMachine(source *models.MachineTemplate) *models.MachineTemplate {
	machine := source.MachineCopy()
	machine.CompatibleInstanceTypes = models.PreferenceOrderedImages(source.CompatibleInstanceTypes)
	return machine
}
