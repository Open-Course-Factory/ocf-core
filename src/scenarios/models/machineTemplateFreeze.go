package models

import (
	"errors"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"gorm.io/gorm"
)

// ErrNoLabToFreezeFor is a freeze that found no lab left on the template: a
// concurrent freeze moved them first.
var ErrNoLabToFreezeFor = errors.New("no lab runs on this machine template any more")

// FreezeForItsLabs keeps template's current version for the labs running on
// it, in every organization: a frozen copy, with the template's images, that
// each of their machines on it now runs on. They keep their machine whoever
// edits the template next. One transaction: no lab is left between the two.
// It returns the frozen copy's id.
func FreezeForItsLabs(db *gorm.DB, template *MachineTemplate, now time.Time) (uuid.UUID, error) {
	var frozenID uuid.UUID
	err := db.Transaction(func(tx *gorm.DB) error {
		images, err := ImagesForACopy(tx, template.ID)
		if err != nil {
			return err
		}
		frozen := frozenVersionOf(template, images, now)
		if err := tx.Create(frozen).Error; err != nil {
			return err
		}
		moved := MachinesRunningOn(tx, template.ID).Update("machine_template_id", frozen.ID)
		if moved.Error != nil {
			return moved.Error
		}
		if moved.RowsAffected == 0 {
			return ErrNoLabToFreezeFor // rolls the copy back
		}
		frozenID = frozen.ID
		return nil
	})
	return frozenID, err
}

// frozenVersionOf is template as it stands, named after the day it was
// frozen; no lab is moved to it after (the lab PATCH refuses frozen ones).
func frozenVersionOf(template *MachineTemplate, images []ScenarioInstanceType, now time.Time) *MachineTemplate {
	day := now.Format(time.DateOnly)
	frozen := template.MachineCopy()
	frozen.Name = withSuffix(template.Name, "-"+day, 255)
	frozen.Title = withSuffix(template.Title, " ("+day+")", 500)
	frozen.Description = template.Description
	frozen.OrganizationID = template.OrganizationID
	frozen.CreatedByID = template.CreatedByID
	frozen.FrozenAt = &now
	// A public template's labs are in other organizations too: they keep
	// reading the version they ran on.
	frozen.IsPublic = template.IsPublic
	frozen.LabOwned = true // kept for its labs, managed through them
	frozen.CompatibleInstanceTypes = images
	return frozen
}

// ImagesForACopy is the template's images as new rows, for a copy of the
// template to take: the one image copy, whatever makes the copy.
func ImagesForACopy(tx *gorm.DB, templateID uuid.UUID) ([]ScenarioInstanceType, error) {
	var images []ScenarioInstanceType
	err := tx.Where("machine_template_id = ?", templateID).Order("priority").Find(&images).Error
	return PreferenceOrderedImages(images), err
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
			return RefreshRecipeHash(tx, templateID)
		}
		for i := range rows {
			rows[i].MachineTemplateID = &templateID
			rows[i].ScenarioID = addedBy
		}
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
		return RefreshRecipeHash(tx, templateID)
	})
}

// withSuffix is value with suffix, value cut first so that the whole fits in
// max characters, its column's size.
func withSuffix(value, suffix string, max int) string {
	room := max - utf8.RuneCountInString(suffix)
	if runes := []rune(value); len(runes) > room {
		value = string(runes[:room])
	}
	return value + suffix
}
