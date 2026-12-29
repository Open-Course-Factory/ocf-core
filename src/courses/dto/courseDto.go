package dto

import (
	"soli/formations/src/courses/models"
)

type GenerateCourseOutput struct {
	Result bool `json:"result"`
}

type GenerateCourseInput struct {
	GenerationId string `binding:"required,uuid" json:"generationId"`
	// CourseId     string `binding:"required" json:"courseId"`
	// ThemeId      string `binding:"required" json:"themeId"`
	Format      *int   `binding:"required" json:"format"`
	AuthorEmail string `binding:"required" json:"authorEmail"`
	// ScheduleId  string `binding:"required" json:"scheduleId"`
}

type CourseInput struct {
	OwnerID             string
	Name                string `binding:"required"`
	Format              *int   `binding:"required,gte=0,lte=1"`
	AuthorEmail         string `binding:"required"`
	Category            string `binding:"required"`
	Version             string
	Title               string `binding:"required"`
	Subtitle            string `json:"subtitles" mapstructure:"subtitles"`
	Header              string `binding:"required"`
	Footer              string `binding:"required"`
	Logo                string
	Description         string
	Prelude             string          `binding:"required"`
	LearningObjectives  string          `json:"learning_objectives" mapstructure:"learning_objectives"`
	ChaptersInput       []*ChapterInput `json:"chapters"`
	GitRepository       string
	GitRepositoryBranch string
	SourcePath          string
	SourceType          string
}

type CourseOutput struct {
	ID                 string          `json:"id"`
	Name               string          `binding:"required" json:"name"`
	Theme              string          `binding:"required" json:"theme"`
	Format             int             `binding:"required" json:"format"`
	AuthorEmail        string          `binding:"required" json:"author_email"`
	Category           string          `binding:"required" json:"category"`
	Version            string          `json:"version"`
	Title              string          `binding:"required" json:"title"`
	Subtitle           string          `json:"subtitles"`
	Header             string          `binding:"required" json:"header"`
	Footer             string          `binding:"required" json:"footer"`
	Logo               string          `json:"logo"`
	Description        string          `json:"description"`
	CourseID_str       string          `binding:"required" json:"course_id_str"`
	ScheduleId         string          `binding:"required"`
	Prelude            string          `binding:"required" json:"prelude"`
	LearningObjectives string          `json:"learning_objectives"`
	ChaptersOutput     []ChapterOutput `json:"chapters"`
}

// EditCourseInput is a sparse PATCH: a nil field was not sent and is left
// alone. Keys are the ones CourseOutput returns, so a form filled from a GET
// sends back the same names. Chapters are managed through their own routes and
// cannot be written here.
type EditCourseInput struct {
	Name               *string `json:"name"`
	Category           *string `json:"category"`
	Version            *string `json:"version"`
	Title              *string `json:"title"`
	Subtitle           *string `json:"subtitles" mapstructure:"subtitles"`
	Header             *string `json:"header"`
	Footer             *string `json:"footer"`
	Logo               *string `json:"logo"`
	Description        *string `json:"description"`
	Prelude            *string `json:"prelude"`
	LearningObjectives *string `json:"learning_objectives" mapstructure:"learning_objectives"`
}

type CreateCourseFromGitOutput struct {
}

type CreateCourseFromGitInput struct {
	Url        string `binding:"required"`
	BranchName string `json:"branch_name,omitempty"`
	Name       string `binding:"required"`
}

type CreateCourseFromSourceOutput struct {
}

type CreateCourseFromSourceInput struct {
	SourceType string `binding:"required" json:"source_type"` // "git" or "local"
	Source     string `binding:"required" json:"source"`      // Repository URL or local path
	Branch     string `json:"branch,omitempty"`               // Only for git sources
	Name       string `binding:"required" json:"name"`
}

func CourseModelToCourseOutputDto(courseModel models.Course) *CourseOutput {

	var chapterOutputs []ChapterOutput
	for _, chapter := range courseModel.Chapters {
		chapterOutputs = append(chapterOutputs, *ChapterModelToChapterOutput(*chapter))
	}

	res := &CourseOutput{
		ID:                 courseModel.ID.String(),
		Name:               courseModel.Name,
		Category:           courseModel.Category,
		Version:            courseModel.Version,
		Title:              courseModel.Title,
		Subtitle:           courseModel.Subtitle,
		Header:             courseModel.Header,
		Footer:             courseModel.Footer,
		Logo:               courseModel.Logo,
		Description:        courseModel.Description,
		CourseID_str:       courseModel.ID.String(),
		Prelude:            courseModel.Prelude,
		LearningObjectives: courseModel.LearningObjectives,
		ChaptersOutput:     chapterOutputs,
	}

	if courseModel.Schedule != nil {
		res.ScheduleId = courseModel.Schedule.ID.String()
	}

	return res
}

func CourseModelToCourseInputDto(courseModel models.Course) *CourseInput {

	var chapterInputs []*ChapterInput
	for _, chapter := range courseModel.Chapters {
		chapterInputs = append(chapterInputs, ChapterModelToChapterInput(*chapter))
	}

	// Default format to 0 (html) when not set (e.g. CLI mode)
	defaultFormat := 0

	// Default author email for CLI usage
	authorEmail := "cli@ocf.local"

	// Default category if not set
	category := courseModel.Category
	if category == "" {
		category = "other"
	}

	return &CourseInput{
		OwnerID:             courseModel.OwnerIDs[0],
		Name:                courseModel.Name,
		Format:              &defaultFormat,
		AuthorEmail:         authorEmail,
		Category:            category,
		Version:             courseModel.Version,
		Title:               courseModel.Title,
		Subtitle:            courseModel.Subtitle,
		Header:              courseModel.Header,
		Footer:              courseModel.Footer,
		Logo:                courseModel.Logo,
		Description:         courseModel.Description,
		Prelude:             courseModel.Prelude,
		LearningObjectives:  courseModel.LearningObjectives,
		ChaptersInput:       chapterInputs,
		GitRepository:       courseModel.GitRepository,
		GitRepositoryBranch: courseModel.GitRepositoryBranch,
		SourcePath:          courseModel.SourcePath,
		SourceType:          courseModel.SourceType,
	}
}
