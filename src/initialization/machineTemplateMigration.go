package initialization

import (
	"fmt"
	"log"
	"strings"

	scenarioModels "soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// legacyScenarioMachine is a scenarios row as the code before machine
// templates wrote it: the machine columns the struct no longer carries.
type legacyScenarioMachine struct {
	ID               uuid.UUID
	InstanceType     string
	OsType           string
	Hostname         string
	ShellPrompt      string
	SessionUser      *int
	RequiredFeatures string
	BuildFeatures    string
	SetupScript      string
	MachineApps      string
	MachineDisplay   string
	MachineBoot      string
}

// MigrateScenarioMachineTemplates gives every scenario without a machine
// template one of its own, copied from the legacy machine columns of its row,
// archived and soft-deleted scenarios included, then points each scenario's
// images at its template. The legacy columns are left in place, unread: they
// are the rollback path. Idempotent: a second run finds no scenario without a
// template and no image without one. An error leaves the labs without their
// machine, so the caller stops startup on it.
func MigrateScenarioMachineTemplates(db *gorm.DB) error {
	// A database created after the move has no legacy columns, and every
	// scenario in it got its template at creation.
	if !db.Migrator().HasColumn("scenarios", "instance_type") {
		return nil
	}
	if err := defaultLegacyInstanceType(db); err != nil {
		return fmt.Errorf("default the legacy scenarios.instance_type: %w", err)
	}
	var migrated int
	err := db.Transaction(func(tx *gorm.DB) error {
		var rows []legacyScenarioMachine
		if err := tx.Table("scenarios").Select(legacyScenarioMachineColumns(tx)).
			Where("machine_template_id IS NULL").Scan(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			if err := giveScenarioItsTemplate(tx, row); err != nil {
				return err
			}
		}
		migrated = len(rows)
		if err := tx.Exec(`UPDATE scenario_instance_types SET machine_template_id =
			(SELECT machine_template_id FROM scenarios WHERE scenarios.id = scenario_instance_types.scenario_id)
			WHERE machine_template_id IS NULL`).Error; err != nil {
			return err
		}
		return refreshMovedRecipes(tx, rows)
	})
	if err != nil {
		return fmt.Errorf("give scenarios their machine templates: %w", err)
	}
	if migrated > 0 {
		log.Printf("[MACHINE-TEMPLATE-MIGRATION] %d scenarios got a machine template", migrated)
	}
	return nil
}

// refreshMovedRecipes recomputes the recipe hash of the templates the move
// made: each got its hash when created, before its images were moved to it.
func refreshMovedRecipes(tx *gorm.DB, rows []legacyScenarioMachine) error {
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	var templateIDs []uuid.UUID
	if err := tx.Table("scenarios").Where("id IN ?", ids).Pluck("machine_template_id", &templateIDs).Error; err != nil {
		return err
	}
	for _, templateID := range templateIDs {
		if err := scenarioModels.RefreshRecipeHash(tx, templateID); err != nil {
			return err
		}
	}
	return nil
}

// RefreshRecipeHashes recomputes every template's stored recipe hash. A
// deploy can change what goes into a recipe (ScriptAsRun's prelude, which
// every build bakes) without any template being edited: re-keyed, the
// recipes get new builds from the build sweep instead of copying stale ones.
// Idempotent: an unchanged hash is not written.
func RefreshRecipeHashes(db *gorm.DB) error {
	var templateIDs []uuid.UUID
	if err := db.Model(&scenarioModels.MachineTemplate{}).Pluck("id", &templateIDs).Error; err != nil {
		return err
	}
	for _, templateID := range templateIDs {
		if err := scenarioModels.RefreshRecipeHash(db, templateID); err != nil {
			return fmt.Errorf("template %s: %w", templateID, err)
		}
	}
	return nil
}

// legacyInstanceTypeColumn is scenarios.instance_type as the code before
// machine templates declared it (NOT NULL), plus a default. SQLite cannot
// alter a column in place; GORM's migrator rebuilds the table from this.
type legacyInstanceTypeColumn struct {
	InstanceType string `gorm:"type:varchar(255);not null;default:''"`
}

func (legacyInstanceTypeColumn) TableName() string { return "scenarios" }

// defaultLegacyInstanceType gives the old NOT NULL scenarios.instance_type a
// default, so that inserting a lab, which no longer names it, succeeds. A
// default rather than dropping NOT NULL: a rollback's AutoMigrate would then
// meet NULLs in a column it declares NOT NULL. It is the only moved column
// declared NOT NULL without a default.
func defaultLegacyInstanceType(db *gorm.DB) error {
	if db.Name() == "postgres" {
		// GORM's Postgres AlterColumn changes the type, not the default.
		return db.Exec("ALTER TABLE scenarios ALTER COLUMN instance_type SET DEFAULT ''").Error
	}
	return db.Migrator().AlterColumn(&legacyInstanceTypeColumn{}, "InstanceType")
}

// legacyScenarioMachineColumns lists the columns to read, qualified with the
// table: session_user is a PostgreSQL keyword, and bare it reads the
// connection's user instead of the column. A machine column the database never
// had (it skipped the release that added it) is left out and reads as empty.
func legacyScenarioMachineColumns(tx *gorm.DB) string {
	columns := []string{"scenarios.id"}
	for _, column := range scenarioModels.MachineTemplateColumns {
		if tx.Migrator().HasColumn("scenarios", column) {
			columns = append(columns, "scenarios."+column)
		}
	}
	return strings.Join(columns, ", ")
}

func giveScenarioItsTemplate(tx *gorm.DB, row legacyScenarioMachine) error {
	template := scenarioModels.MachineTemplate{
		InstanceType:     row.InstanceType,
		OsType:           row.OsType,
		Hostname:         row.Hostname,
		ShellPrompt:      row.ShellPrompt,
		SessionUser:      row.SessionUser,
		RequiredFeatures: row.RequiredFeatures,
		BuildFeatures:    row.BuildFeatures,
		SetupScript:      row.SetupScript,
		MachineApps:      row.MachineApps,
		MachineDisplay:   row.MachineDisplay,
		MachineBoot:      row.MachineBoot,
		LabOwned:         true,
	}
	if err := tx.Create(&template).Error; err != nil {
		return err
	}
	return tx.Table("scenarios").Where("id = ?", row.ID).Update("machine_template_id", template.ID).Error
}

// unnamedStepOneTemplate is a template step 1 made: no name, no author, no
// organization, not public. A template anyone made since has a name
// (ShapeProblems), and one without stays its maker's.
const unnamedStepOneTemplate = "(machine_templates.name IS NULL OR machine_templates.name = '') AND " +
	"(machine_templates.created_by_id IS NULL OR machine_templates.created_by_id = '') AND " +
	"machine_templates.organization_id IS NULL AND machine_templates.is_public = false"

// labIdentity is what a template without a name takes from its lab.
type labIdentity struct {
	MachineTemplateID uuid.UUID
	Name              string
	Title             string
	Description       string
	OrganizationID    *uuid.UUID
	CreatedByID       string
}

// BackfillMachineTemplateIdentity names each template step 1 made
// (unnamedStepOneTemplate) after the lab running on it, with the lab's
// organization and author: the templates the move above made, and those labs
// got while a template held only the machine, soft-deleted ones included.
// It leaves IsPublic off whatever the lab says: publishing a machine is an
// administrator's call. Idempotent: a named template is never touched again.
func BackfillMachineTemplateIdentity(db *gorm.DB) error {
	var labs []labIdentity
	err := db.Table("scenarios").
		Select("scenarios.machine_template_id, scenarios.name, scenarios.title, scenarios.description, scenarios.organization_id, scenarios.created_by_id").
		Joins("JOIN machine_templates ON machine_templates.id = scenarios.machine_template_id").
		Where(unnamedStepOneTemplate).
		Order("scenarios.created_at").
		Scan(&labs).Error
	if err != nil {
		return fmt.Errorf("read the labs of unnamed machine templates: %w", err)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, lab := range labs {
			if err := nameTemplateAfterLab(tx, lab); err != nil {
				return err
			}
		}
		return nil
	})
}

// nameTemplateAfterLab names the template only while it has no name: when
// labs share it, the oldest names it.
func nameTemplateAfterLab(tx *gorm.DB, lab labIdentity) error {
	return tx.Table("machine_templates").
		Where("machine_templates.id = ?", lab.MachineTemplateID).Where(unnamedStepOneTemplate).
		Updates(map[string]any{
			"name":            lab.Name,
			"title":           lab.Title,
			"description":     lab.Description,
			"organization_id": lab.OrganizationID,
			"created_by_id":   lab.CreatedByID,
		}).Error
}

// legacyLabImageForeignKey is the constraint the code before machine
// templates had GORM create from Scenario.CompatibleInstanceTypes.
const legacyLabImageForeignKey = "fk_scenarios_compatible_instance_types"

// DropLabImageForeignKey drops the foreign key from an image to the lab that
// added it. Images belong to a machine template now: a template made outside
// any lab has images that name no lab, and deleting a lab must not take the
// images of a template other labs still run on. Idempotent.
func DropLabImageForeignKey(db *gorm.DB) error {
	if !db.Migrator().HasConstraint(&scenarioModels.ScenarioInstanceType{}, legacyLabImageForeignKey) {
		return nil
	}
	return db.Migrator().DropConstraint(&scenarioModels.ScenarioInstanceType{}, legacyLabImageForeignKey)
}

// MarkExistingTemplatesLabOwned runs before machine_templates is migrated:
// when the table exists without lab_owned, every row in it was made for one
// lab, so the column is added and set for all of them. Later templates say
// for themselves. Idempotent: once the column exists it does nothing.
func MarkExistingTemplatesLabOwned(db *gorm.DB) error {
	migrator := db.Migrator()
	if !migrator.HasTable("machine_templates") || migrator.HasColumn("machine_templates", "lab_owned") {
		return nil
	}
	if err := migrator.AddColumn(&scenarioModels.MachineTemplate{}, "LabOwned"); err != nil {
		return err
	}
	return db.Exec("UPDATE machine_templates SET lab_owned = ?", true).Error
}
