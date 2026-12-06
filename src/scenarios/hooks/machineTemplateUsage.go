package scenarioHooks

import (
	"soli/formations/src/auth/access"
	groupServices "soli/formations/src/groups/services"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// UsageLab is a lab running on a machine template, as the editor sees it.
type UsageLab struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Title string    `json:"title"`
}

// MachineTemplateUsage is who runs on a template: the labs the caller can see,
// and how many others, which the caller is not shown.
type MachineTemplateUsage struct {
	Labs       []UsageLab `json:"labs"`
	OtherCount int        `json:"other_count"`
}

// MachineTemplateUsageFor lists the labs running on the template, split by
// what the caller may see (CanSeeScenario, the rule of the lab list).
func MachineTemplateUsageFor(db *gorm.DB, templateID uuid.UUID, userID string, roles []string) (MachineTemplateUsage, error) {
	var labs []models.Scenario
	if err := models.LabsRunningOn(db, templateID).Select(labVisibilityColumns).Order("name").Find(&labs).Error; err != nil {
		return MachineTemplateUsage{}, err
	}
	usage := MachineTemplateUsage{Labs: []UsageLab{}}
	groupSvc := groupServices.NewGroupService(db)
	for i := range labs {
		visible, err := labVisibleTo(db, groupSvc, &labs[i], userID, roles)
		if err != nil {
			return MachineTemplateUsage{}, err
		}
		if visible {
			usage.Labs = append(usage.Labs, UsageLab{ID: labs[i].ID, Name: labs[i].Name, Title: labs[i].Title})
		} else {
			usage.OtherCount++
		}
	}
	return usage, nil
}

// labVisibilityColumns are the lab columns labVisibleTo reads.
var labVisibilityColumns = []string{"id", "name", "title", "created_by_id", "organization_id", "is_public", "archived_at"}

// labVisibleTo says the caller may see lab (CanSeeScenario, the rule of the
// lab list); an administrator sees every lab.
func labVisibleTo(db *gorm.DB, groupSvc groupServices.GroupService, lab *models.Scenario, userID string, roles []string) (bool, error) {
	if access.IsAdmin(roles) {
		return true, nil
	}
	return CanSeeScenario(db, groupSvc, lab, userID)
}
