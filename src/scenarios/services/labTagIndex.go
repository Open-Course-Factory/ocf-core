package services

import (
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// LabTagIndex is the platform's tags by key, read once for a whole list of
// labs: there are a handful of them.
type LabTagIndex map[string]models.LabTag

// LoadLabTagIndex reads the platform's tags.
func LoadLabTagIndex(db *gorm.DB) (LabTagIndex, error) {
	var tags []models.LabTag
	if err := db.Find(&tags).Error; err != nil {
		return nil, err
	}
	index := make(LabTagIndex, len(tags))
	for _, tag := range tags {
		index[tag.Key] = tag
	}
	return index, nil
}

// Refs are a lab's tags, keyed in its order, as a list draws them in locale.
// A key no tag has is left out. Never nil: a lab without tags is an empty
// list.
func (i LabTagIndex) Refs(keys []string, locale string) []dto.LabTagRef {
	refs := make([]dto.LabTagRef, 0, len(keys))
	for _, key := range keys {
		if tag, ok := i[key]; ok {
			refs = append(refs, dto.LabTagRef{Key: tag.Key, Name: tag.Name(locale), Color: tag.Color})
		}
	}
	return refs
}
