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
	id            string
	name          string
	description   string
	nameEn        string
	descriptionEn string
}

var defaultMachineTemplateCategories = []defaultMachineTemplateCategory{
	{"0193c0de-ca7e-7000-8000-000000000001", "Serveurs", "Serveurs Linux génériques à configurer",
		"Servers", "Generic Linux servers to configure"},
	{"0193c0de-ca7e-7000-8000-000000000002", "Postes clients", "Postes de travail des utilisateurs",
		"Client workstations", "The users' workstations"},
	{"0193c0de-ca7e-7000-8000-000000000003", "Réseau", "Routeurs, pare-feu et équipements réseau",
		"Networking", "Routers, firewalls and network devices"},
	{"0193c0de-ca7e-7000-8000-000000000004", "Stockage et partage", "Serveurs de fichiers, NAS et sauvegarde",
		"Storage and file sharing", "File servers, NAS and backup"},
	{"0193c0de-ca7e-7000-8000-000000000005", "Web", "Serveurs web et reverse proxies",
		"Web", "Web servers and reverse proxies"},
	{"0193c0de-ca7e-7000-8000-000000000006", "Bases de données", "Serveurs de bases de données",
		"Databases", "Database servers"},
}

// SeedMachineTemplateCategories creates the default categories it never
// created, and gives the defaults their English name and description where
// they have none. It never overwrites an administrator's edit, nor brings back
// a category one deleted. Idempotent, and safe when two pods start together.
// ponytail: keyed by id, not name: a category an administrator made by hand
// under a default's name before the seed ran gets a twin.
func SeedMachineTemplateCategories(db *gorm.DB) error {
	if err := createMissingDefaultCategories(db); err != nil {
		return err
	}
	return fillMissingEnglishOfDefaultCategories(db)
}

func createMissingDefaultCategories(db *gorm.DB) error {
	categories := make([]scenarioModels.MachineTemplateCategory, 0, len(defaultMachineTemplateCategories))
	for i, category := range defaultMachineTemplateCategories {
		categories = append(categories, scenarioModels.MachineTemplateCategory{
			BaseModel:     entityManagementModels.BaseModel{ID: uuid.MustParse(category.id)},
			Name:          category.name,
			Description:   category.description,
			NameEn:        &category.nameEn,
			DescriptionEn: &category.descriptionEn,
			DisplayOrder:  i + 1,
		})
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&categories).Error
}

// fillMissingEnglishOfDefaultCategories reaches the defaults seeded before the
// categories had English names. An administrator who blanks one of them gets
// it back at the next start: NULL cannot tell the two apart.
func fillMissingEnglishOfDefaultCategories(db *gorm.DB) error {
	for _, category := range defaultMachineTemplateCategories {
		for column, value := range map[string]string{"name_en": category.nameEn, "description_en": category.descriptionEn} {
			if err := db.Model(&scenarioModels.MachineTemplateCategory{}).
				Where("id = ? AND "+column+" IS NULL", category.id).Update(column, value).Error; err != nil {
				return err
			}
		}
	}
	return nil
}
