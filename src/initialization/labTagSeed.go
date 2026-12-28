package initialization

import (
	scenarioModels "soli/formations/src/scenarios/models"

	"gorm.io/gorm"
)

// defaultLabTags are the tags the platform starts with, in list order: the
// subjects labs were filed under before tags were the platform's to keep.
var defaultLabTags = []scenarioModels.LabTag{
	{Key: "linux", NameFr: "Linux et shell", NameEn: "Linux and shell", Color: scenarioModels.LabTagColorGreen},
	{Key: "sysadmin", NameFr: "Administration système", NameEn: "System administration", Color: scenarioModels.LabTagColorBlue},
	{Key: "network", NameFr: "Réseau", NameEn: "Networking", Color: scenarioModels.LabTagColorViolet},
	{Key: "containers", NameFr: "Conteneurs", NameEn: "Containers", Color: scenarioModels.LabTagColorTeal},
	{Key: "programming", NameFr: "Programmation", NameEn: "Programming", Color: scenarioModels.LabTagColorYellow},
	{Key: "security", NameFr: "Sécurité", NameEn: "Security", Color: scenarioModels.LabTagColorRose},
}

// SeedLabTags creates the default tags it never created. A tag an
// administrator edited keeps the edit, and one they deleted stays deleted: a
// key is looked up among the deleted rows too.
func SeedLabTags(db *gorm.DB) error {
	for position, tag := range defaultLabTags {
		var existing int64
		if err := db.Unscoped().Model(&scenarioModels.LabTag{}).Where("key = ?", tag.Key).Count(&existing).Error; err != nil {
			return err
		}
		if existing > 0 {
			continue
		}
		tag.Position = position + 1
		if err := db.Create(&tag).Error; err != nil {
			return err
		}
	}
	return nil
}
