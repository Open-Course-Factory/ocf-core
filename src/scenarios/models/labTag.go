package models

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"gorm.io/gorm"
)

// LabTag is a tag the platform offers labs: a lab names its own by key
// (Scenario.TagKeys), and the first one gives the lab its colour. Platform
// administrators keep the list; every member reads it.
type LabTag struct {
	entityManagementModels.BaseModel
	// Key is what a lab names the tag by. It never changes: a lab would name
	// a tag that is gone.
	Key    string `gorm:"type:varchar(40);not null;index" json:"key" mapstructure:"key"`
	NameFr string `gorm:"type:varchar(60);not null" json:"name_fr" mapstructure:"name_fr"`
	NameEn string `gorm:"type:varchar(60);not null" json:"name_en" mapstructure:"name_en"`
	// Color is one of the LabTagColors, the palette the page draws tags in.
	Color string `gorm:"type:varchar(20);not null" json:"color" mapstructure:"color"`
	// Position is the tag's place in the list, smallest first.
	Position int `gorm:"not null;default:0" json:"position" mapstructure:"position"`
}

func (LabTag) TableName() string {
	return "lab_tags"
}

func (t LabTag) GetBaseModel() entityManagementModels.BaseModel {
	return t.BaseModel
}

func (t LabTag) GetReferenceObject() string {
	return "LabTag"
}

// The palette a tag's colour is one of.
const (
	LabTagColorGreen   = "green"
	LabTagColorBlue    = "blue"
	LabTagColorViolet  = "violet"
	LabTagColorTeal    = "teal"
	LabTagColorYellow  = "yellow"
	LabTagColorRose    = "rose"
	LabTagColorMagenta = "magenta"
	LabTagColorNavy    = "navy"
)

// LabTagColors is the palette, in the order a picker shows it.
var LabTagColors = []string{LabTagColorGreen, LabTagColorBlue, LabTagColorViolet, LabTagColorTeal,
	LabTagColorYellow, LabTagColorRose, LabTagColorMagenta, LabTagColorNavy}

// LabTagsProblem says what is wrong with the tags a lab would carry, "" when
// nothing is: a key twice, or a key no tag has. The one check of a lab's tags,
// on the generic routes, the import and the seed.
func LabTagsProblem(db *gorm.DB, keys []string) (string, error) {
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if seen[key] {
			return fmt.Sprintf("tag_keys: %q is there twice", key), nil
		}
		seen[key] = true
	}
	if len(keys) == 0 {
		return "", nil
	}
	var known []string
	if err := db.Model(&LabTag{}).Where("key IN ?", keys).Pluck("key", &known).Error; err != nil {
		return "", err
	}
	for _, key := range keys {
		if !slices.Contains(known, key) {
			return fmt.Sprintf("tag_keys: %q is not one of the platform's tags", key), nil
		}
	}
	return "", nil
}

// LabsCarryingTag counts the labs that carry the tag key. A lab's tags are a
// JSON list, so the key is matched with its quotes: "network" is not found in
// a lab tagged "network-more".
func LabsCarryingTag(db *gorm.DB, key string) (int64, error) {
	var count int64
	err := db.Model(&Scenario{}).Where("tag_keys LIKE ?", "%"+strconv.Quote(key)+"%").Count(&count).Error
	return count, err
}

// Name is the tag's name in locale: English for "en", French for any other,
// the other one when that one is empty.
func (t LabTag) Name(locale string) string {
	if locale == "en" {
		return cmp.Or(t.NameEn, t.NameFr)
	}
	return cmp.Or(t.NameFr, t.NameEn)
}
