package services

import (
	"fmt"

	entityManagementModels "soli/formations/src/entityManagement/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// StepText is the prose a learner reads on a step, in their session's language.
type StepText struct {
	Title string
	Text  string
	Hint  string
}

// ResolveStepText assembles a step's prose for one locale.
//
// Two layers, in order: the step's own content, and then the locale's
// translation laid over it.
//
// A field the translation leaves empty keeps the default. An empty column means
// the field has not been translated yet, and treating it as an instruction to
// serve nothing would turn a half-finished translation into blank steps. The
// same reasoning as withoutUnseenScripts on the editor side: "" is absence, not
// a value.
//
// An empty locale — every session that exists today — short-circuits before the
// query, so nothing pays for a feature it does not use.
func ResolveStepText(db *gorm.DB, step models.ScenarioStep, locale string) StepText {
	text := StepText{
		Title: step.Title,
		Text:  step.TextContent,
		Hint:  step.HintContent,
	}
	if translation, ok := findStepTranslation(db, step.ID, locale); ok {
		applyStepTranslation(&text, translation)
	}
	return text
}

func applyStepTranslation(text *StepText, translation models.ScenarioStepTranslation) {
	overlay(&text.Title, translation.Title)
	overlay(&text.Text, translation.TextContent)
	overlay(&text.Hint, translation.HintContent)
}

// StepHints returns the progressive hints a learner reveals on a step, in the
// session's language. Whether a step has progressive hints is the step's own
// rows' say; the locale only changes their words: the translation's hint,
// split by BuildStepHints, replaces them when it has one. An empty translated
// hint is absence, as in ResolveStepText.
func StepHints(db *gorm.DB, step models.ScenarioStep, locale string) ([]models.ScenarioStepHint, error) {
	var hints []models.ScenarioStepHint
	if err := db.Where("step_id = ?", step.ID).Order("level ASC").Find(&hints).Error; err != nil {
		return nil, fmt.Errorf("failed to load step hints: %w", err)
	}
	if len(hints) == 0 {
		return nil, nil
	}
	if translation, ok := findStepTranslation(db, step.ID, locale); ok && translation.HintContent != "" {
		return BuildStepHints(translation.HintContent), nil
	}
	return hints, nil
}

// findStepTranslation loads a step's translation for one locale. An empty
// locale — a session with no language chosen — short-circuits before the query.
func findStepTranslation(db *gorm.DB, stepID uuid.UUID, locale string) (models.ScenarioStepTranslation, bool) {
	var translation models.ScenarioStepTranslation
	if locale == "" {
		return translation, false
	}
	err := db.Where("step_id = ? AND locale = ?", stepID, locale).First(&translation).Error
	return translation, err == nil
}

func overlay(field *string, translated string) {
	if translated != "" {
		*field = translated
	}
}

// ScenarioProse is everything a learner reads that is not a step: the card's
// words, the briefing that opens the session, and the text that closes it.
type ScenarioProse struct {
	Title       string
	Description string
	Intro       string
	Finish      string
}

// ResolveScenarioText assembles a scenario's own prose for one locale.
//
// The steps already resolve this way, and the briefing did not: it was fetched
// straight off the scenario, so a session played in French opened with an
// English welcome and closed with an English farewell. Same text, two paths,
// one of which forgot — so this is the path, and the card's per-locale map
// below lays its two fields over the same rule.
//
// Empty locale short-circuits, and an untranslated field keeps the original:
// prose that falls back is merely untranslated, which is not the same hazard as
// a path that falls back and points at a directory nobody has.
func ResolveScenarioText(db *gorm.DB, scenario models.Scenario, locale string) ScenarioProse {
	prose := ScenarioProse{
		Title:       scenario.Title,
		Description: scenario.Description,
		Intro:       scenario.IntroText,
		Finish:      scenario.FinishText,
	}
	if locale == "" {
		return prose
	}

	var translation models.ScenarioTranslation
	if err := db.Where("scenario_id = ? AND locale = ?", scenario.ID, locale).
		First(&translation).Error; err != nil {
		return prose
	}

	applyScenarioTranslation(&prose, translation)
	return prose
}

// applyScenarioTranslation is the one place a scenario's translation is laid
// over its defaults, so the card and the player cannot disagree about what a
// half-filled translation means.
func applyScenarioTranslation(prose *ScenarioProse, translation models.ScenarioTranslation) {
	overlay(&prose.Title, translation.Title)
	overlay(&prose.Description, translation.Description)
	overlay(&prose.Intro, translation.IntroText)
	overlay(&prose.Finish, translation.FinishText)
}

// ScenarioTextByLocale gives a card its text in every language it is offered
// in, keyed by locale.
//
// All of them at once, because the picker sits on the card: a learner changing
// a dropdown expects the words beside it to change, and a card that blanked
// while it asked the server would make choosing a language feel like loading a
// page.
//
// An untranslated field falls back to the original. On a card that is the right
// answer — a description still in English is readable, and the alternative is a
// blank card for a language whose steps are all translated. It differs from the
// world's names, where falling back would point at a directory that does not
// exist.
//
// Empty for a single-language scenario: there is no choice to preview.
func ScenarioTextByLocale(db *gorm.DB, scenario models.Scenario) (map[string]dto.ScenarioText, error) {
	locales, err := scenario.GetLocales()
	if err != nil || len(locales) < 2 {
		return nil, err
	}

	// The rows are read in one query rather than per locale, because this runs
	// over the whole catalogue.
	translations, err := LoadScenarioTranslations(db, []uuid.UUID{scenario.ID}, locales)
	if err != nil {
		return nil, err
	}
	text := make(map[string]dto.ScenarioText, len(locales))
	for _, locale := range locales {
		text[locale] = translations.Text(scenario, locale)
	}
	return text, nil
}

// ScenarioTranslations are the translation rows of a list's scenarios, read
// in one query, so a list shows each lab's title and description in a
// language without asking once per lab.
type ScenarioTranslations map[scenarioLocale]models.ScenarioTranslation

type scenarioLocale struct {
	scenarioID uuid.UUID
	locale     string
}

// LoadScenarioTranslations reads the translations of scenarioIDs into locales.
// None to read, nothing asked.
func LoadScenarioTranslations(db *gorm.DB, scenarioIDs []uuid.UUID, locales []string) (ScenarioTranslations, error) {
	translations := ScenarioTranslations{}
	if len(scenarioIDs) == 0 || len(locales) == 0 {
		return translations, nil
	}
	var rows []models.ScenarioTranslation
	if err := db.Where("scenario_id IN ? AND locale IN ?", scenarioIDs, locales).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		translations[scenarioLocale{row.ScenarioID, row.Locale}] = row
	}
	return translations, nil
}

// Text is scenario's title and description in locale, by the rule of
// ResolveScenarioText: its own wording where the translation has none, and
// for a locale it is not translated into.
func (t ScenarioTranslations) Text(scenario models.Scenario, locale string) dto.ScenarioText {
	prose := ScenarioProse{Title: scenario.Title, Description: scenario.Description}
	if translation, ok := t[scenarioLocale{scenario.ID, locale}]; ok {
		applyScenarioTranslation(&prose, translation)
	}
	return dto.ScenarioText{Title: prose.Title, Description: prose.Description}
}

// Title is the title of the lab scenarioID, whose own title is ownTitle, in
// locale, by the rule of Text: for a list that read the title alone.
func (t ScenarioTranslations) Title(scenarioID uuid.UUID, ownTitle, locale string) string {
	return t.Text(models.Scenario{BaseModel: entityManagementModels.BaseModel{ID: scenarioID}, Title: ownTitle}, locale).Title
}

// StepTranslations are the translation rows of many steps, read in one query,
// for a view that shows the steps of several runs.
type StepTranslations map[stepLocale]models.ScenarioStepTranslation

type stepLocale struct {
	stepID uuid.UUID
	locale string
}

// LoadStepTranslations reads the translations of stepIDs into locales. None to
// read, nothing asked.
func LoadStepTranslations(db *gorm.DB, stepIDs []uuid.UUID, locales []string) (StepTranslations, error) {
	translations := StepTranslations{}
	if len(stepIDs) == 0 || len(locales) == 0 {
		return translations, nil
	}
	var rows []models.ScenarioStepTranslation
	if err := db.Where("step_id IN ? AND locale IN ?", stepIDs, locales).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		translations[stepLocale{row.StepID, row.Locale}] = row
	}
	return translations, nil
}

// Text is step's prose in locale, by the rule of ResolveStepText.
func (t StepTranslations) Text(step models.ScenarioStep, locale string) StepText {
	text := StepText{Title: step.Title, Text: step.TextContent, Hint: step.HintContent}
	if translation, ok := t[stepLocale{step.ID, locale}]; ok {
		applyStepTranslation(&text, translation)
	}
	return text
}
