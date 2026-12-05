package models

import (
	"errors"
	"time"

	"github.com/google/uuid"

	"gorm.io/gorm"
)

// ErrNoLabToFreezeFor is a freeze that found no lab left on the template: a
// concurrent freeze moved them first.
var ErrNoLabToFreezeFor = errors.New("no lab runs on this machine template any more")

// FreezeForItsLabs keeps template's current version for the labs running on
// it, in every organization, deleted labs included: a frozen copy, with the
// template's images, that each of those labs now runs on. They keep their machine whoever edits the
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
		// Deleted labs too: a restored lab runs on the version it ran on.
		moved := tx.Unscoped().Model(&Scenario{}).Where("machine_template_id = ?", template.ID).
			Update("machine_template_id", frozen.ID)
		if moved.Error != nil {
			return moved.Error
		}
		if moved.RowsAffected == 0 {
			return ErrNoLabToFreezeFor // rolls the copy back
		}
		return nil
	})
}

// frozenVersionOf is template as it stands, named after the day it was
// frozen; no lab is moved to it after (the lab PATCH refuses frozen ones).
func frozenVersionOf(template *MachineTemplate, images []ScenarioInstanceType, now time.Time) *MachineTemplate {
	day := now.Format(time.DateOnly)
	frozen := template.MachineCopy()
	frozen.Name = template.Name + "-" + day
	frozen.Title = template.Title + " (" + day + ")"
	frozen.Description = template.Description
	frozen.OrganizationID = template.OrganizationID
	frozen.CreatedByID = template.CreatedByID
	frozen.FrozenAt = &now
	// A public template's labs are in other organizations too: they keep
	// reading the version they ran on.
	frozen.IsPublic = template.IsPublic
	frozen.LabOwned = true // kept for its labs: it goes with the last of them
	frozen.CompatibleInstanceTypes = PreferenceOrderedImages(images)
	return frozen
}

// ReplaceTemplateImages makes images the template's images, cleaned like a
// lab's (PreferenceOrderedImages), in one transaction. addedBy is the lab
// that brought them, uuid.Nil when none did.
func ReplaceTemplateImages(db *gorm.DB, templateID, addedBy uuid.UUID, images []ScenarioInstanceType) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("machine_template_id = ?", templateID).Delete(&ScenarioInstanceType{}).Error; err != nil {
			return err
		}
		rows := PreferenceOrderedImages(images)
		if len(rows) == 0 {
			return nil
		}
		for i := range rows {
			rows[i].MachineTemplateID = &templateID
			rows[i].ScenarioID = addedBy
		}
		return tx.Create(&rows).Error
	})
}
