package scenarioRegistration

import (
	sqldb "soli/formations/src/db"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/services"
	"soli/formations/src/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// scenarioTagsComputed is the generic read's Computed: FillScenarioTags in the
// request's language, on the framework's database.
func scenarioTagsComputed(c *gin.Context, items []*dto.ScenarioOutput) error {
	return FillScenarioTags(sqldb.DB, utils.RequestLocale(c), items...)
}

// FillScenarioTags draws the tags of every scenario output in locale, reading
// the platform's tags once. Every route that answers a ScenarioOutput goes
// through it.
func FillScenarioTags(db *gorm.DB, locale string, outputs ...*dto.ScenarioOutput) error {
	if len(outputs) == 0 {
		return nil
	}
	index, err := services.LoadLabTagIndex(db)
	if err != nil {
		return err
	}
	for _, out := range outputs {
		out.Tags = index.Refs(out.TagKeys, locale)
	}
	return nil
}

// assignmentScenarioTagsComputed draws the tags of each assignment's lab
// summary, as scenarioTagsComputed draws a lab's.
func assignmentScenarioTagsComputed(c *gin.Context, items []*dto.ScenarioAssignmentOutput) error {
	summaries := make([]*dto.ScenarioOutput, 0, len(items))
	for _, item := range items {
		if item.Scenario != nil {
			summaries = append(summaries, item.Scenario)
		}
	}
	return FillScenarioTags(sqldb.DB, utils.RequestLocale(c), summaries...)
}
