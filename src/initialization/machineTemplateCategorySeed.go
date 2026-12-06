package initialization

import (
	entityManagementModels "soli/formations/src/entityManagement/models"
	scenarioModels "soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// defaultMachineTemplateCategory is one category the template library starts
// with. Its id is fixed: a category an administrator renamed or deleted (the
// delete is soft, the row stays) keeps that id, so the seed finds it and
// creates nothing.
type defaultMachineTemplateCategory struct {
	id          string
	name        string
	description string
}

var defaultMachineTemplateCategories = []defaultMachineTemplateCategory{
	{"0193c0de-ca7e-7000-8000-000000000001", "Serveurs", "Serveurs Linux génériques à configurer"},
	{"0193c0de-ca7e-7000-8000-000000000002", "Postes clients", "Postes de travail des utilisateurs"},
	{"0193c0de-ca7e-7000-8000-000000000003", "Réseau", "Routeurs, pare-feu et équipements réseau"},
	{"0193c0de-ca7e-7000-8000-000000000004", "Stockage et partage", "Serveurs de fichiers, NAS et sauvegarde"},
	{"0193c0de-ca7e-7000-8000-000000000005", "Web", "Serveurs web et reverse proxies"},
	{"0193c0de-ca7e-7000-8000-000000000006", "Bases de données", "Serveurs de bases de données"},
}

// SeedMachineTemplateCategories creates the default categories it never
// created. It never overwrites an administrator's edit, nor brings back a
// category one deleted. Idempotent, and safe when two pods start together.
// ponytail: keyed by id, not name: a category an administrator made by hand
// under a default's name before the seed ran gets a twin.
func SeedMachineTemplateCategories(db *gorm.DB) error {
	categories := make([]scenarioModels.MachineTemplateCategory, 0, len(defaultMachineTemplateCategories))
	for i, category := range defaultMachineTemplateCategories {
		categories = append(categories, scenarioModels.MachineTemplateCategory{
			BaseModel:    entityManagementModels.BaseModel{ID: uuid.MustParse(category.id)},
			Name:         category.name,
			Description:  category.description,
			DisplayOrder: i + 1,
		})
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&categories).Error
}
