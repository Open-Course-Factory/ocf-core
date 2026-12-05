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

// InUse says a lab runs on the template.
func (u MachineTemplateUsage) InUse() bool {
	return len(u.Labs) > 0 || u.OtherCount > 0
}

// MachineTemplateUsageFor lists the labs running on the template, split by
// what the caller may see (CanSeeScenario, the rule of the lab list).
func MachineTemplateUsageFor(db *gorm.DB, templateID uuid.UUID, userID string, roles []string) (MachineTemplateUsage, error) {
	var labs []models.Scenario
	// Deleted labs too: a restored lab runs on its template again.
	if err := db.Unscoped().Select("id", "name", "title", "created_by_id", "organization_id", "is_public", "archived_at").
		Where("machine_template_id = ?", templateID).Order("name").Find(&labs).Error; err != nil {
		return MachineTemplateUsage{}, err
	}
	usage := MachineTemplateUsage{Labs: []UsageLab{}}
	groupSvc := groupServices.NewGroupService(db)
	for i := range labs {
		visible := access.IsAdmin(roles)
		if !visible {
			var err error
			if visible, err = CanSeeScenario(db, groupSvc, &labs[i], userID); err != nil {
				return MachineTemplateUsage{}, err
			}
		}
		if visible {
			usage.Labs = append(usage.Labs, UsageLab{ID: labs[i].ID, Name: labs[i].Name, Title: labs[i].Title})
		} else {
			usage.OtherCount++
		}
	}
	return usage, nil
}
