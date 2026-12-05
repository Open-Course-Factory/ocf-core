package models

import (
	"time"

	"github.com/google/uuid"

	"gorm.io/gorm"
)

// FreezeForItsLabs keeps template's current version for the labs running on
// it, in every organization: a frozen copy, with the template's images, that
// each of those labs now runs on. They keep their machine whoever edits the
// template next. One transaction: no lab is left between the two.
func FreezeForItsLabs(db *gorm.DB, template *MachineTemplate, now time.Time) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var images []ScenarioInstanceType
		if err := tx.Where("machine_template_id = ?", template.ID).Order("priority").Find(&images).Error; err != nil {
			return err
		}
		frozen := frozenVersionOf(template, images, now)
		if err := tx.Create(frozen).Error; err != nil {
			return err
		}
		return tx.Model(&Scenario{}).Where("machine_template_id = ?", template.ID).
			Update("machine_template_id", frozen.ID).Error
	})
}

// frozenVersionOf is template as it stands, named after the day it was
// frozen, never offered to new labs.
func frozenVersionOf(template *MachineTemplate, images []ScenarioInstanceType, now time.Time) *MachineTemplate {
	day := now.Format(time.DateOnly)
	frozen := template.MachineCopy()
	frozen.Name = template.Name + "-" + day
	frozen.Title = template.Title + " (" + day + ")"
	frozen.Description = template.Description
	frozen.OrganizationID = template.OrganizationID
	frozen.CreatedByID = template.CreatedByID
	frozen.FrozenAt = &now
	frozen.CompatibleInstanceTypes = CopiesOfImages(images)
	return frozen
}

// CopiesOfImages are new rows for images, for another template: each still
// names the lab that added it.
func CopiesOfImages(images []ScenarioInstanceType) []ScenarioInstanceType {
	copies := make([]ScenarioInstanceType, 0, len(images))
	for _, image := range images {
		copies = append(copies, ScenarioInstanceType{
			ScenarioID: image.ScenarioID, InstanceType: image.InstanceType, OsType: image.OsType, Priority: image.Priority,
		})
	}
	return copies
}

// ReplaceTemplateImages makes images the template's images, in one
// transaction. They name no lab: the template's author chose them.
func ReplaceTemplateImages(db *gorm.DB, templateID uuid.UUID, images []ScenarioInstanceType) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("machine_template_id = ?", templateID).Delete(&ScenarioInstanceType{}).Error; err != nil {
			return err
		}
		rows := CopiesOfImages(images)
		if len(rows) == 0 {
			return nil
		}
		for i := range rows {
			rows[i].MachineTemplateID = &templateID
		}
		return tx.Create(&rows).Error
	})
}
