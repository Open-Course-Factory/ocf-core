package services

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// ScenarioContentError lists everything wrong with an imported scenario, each
// problem naming the step and the field. It is the author's mistake, not the
// server's, and every one is reported at once: an author fixing a file one
// refusal at a time — often by pasting it back into an assistant — gives up
// long before the last one.
type ScenarioContentError struct {
	Problems []string
}

func (e *ScenarioContentError) Error() string {
	return "the scenario is not valid: " + strings.Join(e.Problems, "; ")
}

// contentErrorOrNil keeps a nil error nil: a typed nil pointer in an error
// interface is not equal to nil, and every caller would then fail.
func contentErrorOrNil(problems []string) error {
	if len(problems) == 0 {
		return nil
	}
	return &ScenarioContentError{Problems: problems}
}

var (
	knownStepTypes      = []string{models.StepTypeTerminal, models.StepTypeFlag, models.StepTypeQuiz, "info", models.StepTypeSurvey}
	knownQuestionTypes  = []string{"multiple_choice", "multi_answer", "free_text", "true_false"}
	surveyQuestionTypes = []string{"multiple_choice", "multi_answer", "free_text"}
)

// ScenarioContentProblems checks a scenario built from imported content,
// before anything is written. The seed, import-json and archive paths all
// build a models.Scenario first and all call this, so a file means the same
// thing however it arrives.
//
// ocf-front's src/utils/scenarioAiPrompt.ts documents the rules below for
// teachers' AI assistants; update it with any change here.
//
// Steps must already be through models.NormalizeFlagStep, which every builder
// does: the type checked here is the type that would be stored.
func ScenarioContentProblems(scenario *models.Scenario) []string {
	var problems []string
	if strings.TrimSpace(scenario.Title) == "" {
		problems = append(problems, "title is empty")
	}
	// Content without a machine (a bare draft) has no machine to check.
	if machine := scenario.MainTemplate(); machine != nil && machine.Hostname != "" {
		if err := models.ValidateScenarioHostname(machine.Hostname); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if machine := scenario.MainTemplate(); machine != nil {
		if problem := models.PortsProblem(machine.Ports); problem != "" {
			problems = append(problems, problem)
		}
	}
	for _, problem := range scenario.SettingProblems() {
		problems = append(problems, problem.Problem)
	}
	if len(scenario.Steps) == 0 {
		problems = append(problems, "the scenario has no steps")
	}
	for i, step := range scenario.Steps {
		problems = append(problems, stepContentProblems(i+1, step)...)
	}
	return problems
}

func stepContentProblems(number int, step models.ScenarioStep) []string {
	label := fmt.Sprintf("step %d (%s)", number, step.Title)
	var problems []string
	if strings.TrimSpace(step.Title) == "" {
		problems = append(problems, fmt.Sprintf("step %d: title is empty", number))
	}
	if !slices.Contains(knownStepTypes, step.StepType) {
		// Nothing else about the step can be judged without knowing its kind.
		return append(problems, fmt.Sprintf("%s: step_type %q is not one of %s",
			label, step.StepType, strings.Join(knownStepTypes, ", ")))
	}
	if problem := models.QuizScoringProblem(step.QuizScoringMode, step.QuizWrongPenalty); problem != "" {
		problems = append(problems, label+": "+problem)
	}
	if !stepHasAWayThrough(step) {
		problems = append(problems, fmt.Sprintf("%s: a %s step needs at least one question", label, step.StepType))
	}
	checkQuestion := questionProblem
	if step.StepType == models.StepTypeSurvey {
		checkQuestion = surveyQuestionProblem
	}
	for i, q := range step.Questions {
		if problem := checkQuestion(q); problem != "" {
			problems = append(problems, fmt.Sprintf("%s, question %d: %s", label, i+1, problem))
		}
	}
	return problems
}

// questionProblem says what is wrong with one quiz question, or "".
func questionProblem(q models.ScenarioStepQuestion) string {
	if strings.TrimSpace(q.QuestionText) == "" {
		return "question_text is empty"
	}
	if q.OptionPoints != "" && q.QuestionType != "multiple_choice" {
		return "option_points is only for multiple_choice questions"
	}
	switch q.QuestionType {
	case "multiple_choice":
		if problem := optionAnswerProblem(q.Options, q.CorrectAnswer, singleOptionIndex); problem != "" {
			return problem
		}
		return optionPointsProblem(q)
	case "multi_answer":
		return optionAnswerProblem(q.Options, q.CorrectAnswer, sortedOptionIndexes)
	case "true_false":
		if q.CorrectAnswer != "true" && q.CorrectAnswer != "false" {
			return fmt.Sprintf("correct_answer %q must be \"true\" or \"false\"", q.CorrectAnswer)
		}
	case "free_text":
		if strings.TrimSpace(q.CorrectAnswer) == "" {
			return "correct_answer is empty"
		}
	default:
		return fmt.Sprintf("question_type %q is not one of %s", q.QuestionType, strings.Join(knownQuestionTypes, ", "))
	}
	return ""
}

// optionPointsProblem checks a multiple_choice question's per-option points,
// once its options and correct_answer are known good. correct_answer must name
// a best option: it is what the correction shows as the answer.
func optionPointsProblem(q models.ScenarioStepQuestion) string {
	points, err := q.ParsedOptionPoints()
	if err != nil {
		return fmt.Sprintf("option_points must be a JSON array of integers encoded as a string, like \"[3,1,0,2]\" (got %q)", q.OptionPoints)
	}
	if points == nil {
		return ""
	}
	options, _ := optionCount(q.Options)
	if len(points) != options {
		return fmt.Sprintf("option_points has %d values for %d options", len(points), options)
	}
	if slices.Min(points) < 0 {
		return "option_points must not be negative"
	}
	best := slices.Max(points)
	if best == 0 {
		return "option_points needs at least one option worth more than 0"
	}
	if correct, _ := strconv.Atoi(q.CorrectAnswer); points[correct] != best {
		return fmt.Sprintf("correct_answer %q is worth %d points, but the best option is worth %d", q.CorrectAnswer, points[correct], best)
	}
	return ""
}

// surveyQuestionProblem says what is wrong with one survey question, or "".
// A survey has no right answers, so correct_answer is never judged (one left
// over from a quiz is harmless), and true/false — a quiz device — is refused.
func surveyQuestionProblem(q models.ScenarioStepQuestion) string {
	if strings.TrimSpace(q.QuestionText) == "" {
		return "question_text is empty"
	}
	switch q.QuestionType {
	case "multiple_choice", "multi_answer":
		_, problem := optionCount(q.Options)
		return problem
	case "free_text":
		return ""
	default:
		return fmt.Sprintf("question_type %q is not one of %s in a survey", q.QuestionType, strings.Join(surveyQuestionTypes, ", "))
	}
}

// optionAnswerProblem checks a choice question's options, then its answer
// with answerProblem.
func optionAnswerProblem(rawOptions, correctAnswer string, answerProblem func(answer string, options int) string) string {
	count, problem := optionCount(rawOptions)
	if problem != "" {
		return problem
	}
	return answerProblem(correctAnswer, count)
}

// optionCount parses a choice question's options and returns how many there
// are, or what is wrong with them.
func optionCount(rawOptions string) (int, string) {
	var options []string
	if err := json.Unmarshal([]byte(rawOptions), &options); err != nil {
		return 0, fmt.Sprintf("options must be a JSON array of strings encoded as a string, like \"[\\\"yes\\\", \\\"no\\\"]\" (got %q)", rawOptions)
	}
	if len(options) < 2 {
		return 0, fmt.Sprintf("options needs at least 2 choices (got %d)", len(options))
	}
	return len(options), ""
}

// The grader compares the learner's submission to correct_answer as a string,
// so the answer must be spelled exactly as the quiz panel submits it: an
// option's index for multiple_choice, the sorted index array for multi_answer.

func singleOptionIndex(answer string, options int) string {
	index, err := strconv.Atoi(answer)
	if err != nil || index < 0 || index >= options || strconv.Itoa(index) != answer {
		return fmt.Sprintf("correct_answer %q is not an option index (0 to %d for %d options)", answer, options-1, options)
	}
	return ""
}

func sortedOptionIndexes(answer string, options int) string {
	var indexes []int
	canonical := false
	if json.Unmarshal([]byte(answer), &indexes) == nil && len(indexes) > 0 {
		encoded, _ := json.Marshal(indexes)
		canonical = string(encoded) == answer && slices.IsSorted(indexes) &&
			len(slices.Compact(slices.Clone(indexes))) == len(indexes) &&
			indexes[0] >= 0 && indexes[len(indexes)-1] < options
	}
	if !canonical {
		return fmt.Sprintf("correct_answer %q must list the right option indexes (0 to %d), sorted, without spaces, like \"[0,2]\"", answer, options-1)
	}
	return ""
}

// labTagsContentProblems is models.LabTagsProblem for imported content, as a
// problem list.
func labTagsContentProblems(db *gorm.DB, tags []string) ([]string, error) {
	problem, err := models.LabTagsProblem(db, tags)
	if err != nil || problem == "" {
		return nil, err
	}
	return []string{problem}, nil
}

// encodedTags is tags as their serializer:json column holds them: an update
// map does not run the field's serializer.
func encodedTags(tags []string) string {
	encoded, _ := json.Marshal(tags) // a []string always encodes
	return string(encoded)
}
