package models

import (
	entityManagementModels "soli/formations/src/entityManagement/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TemplateBuild is what ocf-core last heard of a backend's build of a recipe
// (MachineTemplate.RecipeHash). It belongs to the recipe, not to a template:
// templates sharing a recipe, a frozen copy and its original, share their
// builds. Only the server writes it.
type TemplateBuild struct {
	entityManagementModels.BaseModel
	Hash    string `gorm:"type:varchar(16);not null;uniqueIndex:idx_template_build_recipe_backend" json:"hash"`
	Backend string `gorm:"type:varchar(255);not null;uniqueIndex:idx_template_build_recipe_backend" json:"backend"`
	// Status is one of the TemplateBuild* values.
	Status  string `gorm:"type:varchar(20);not null" json:"status"`
	Message string `gorm:"type:text" json:"message,omitempty"`
	// ScriptFailures counts the builds in a row whose setup script failed;
	// a ready build resets it. The sweep retries a recipe that keeps failing
	// less often.
	ScriptFailures int `gorm:"not null;default:0" json:"script_failures"`
}

func (b TemplateBuild) GetBaseModel() entityManagementModels.BaseModel { return b.BaseModel }

func (b TemplateBuild) GetReferenceObject() string { return "TemplateBuild" }

func (TemplateBuild) TableName() string { return "template_builds" }

// Template build states. Building, ready and error are tt-backend's;
// unsupported is a tt-backend without template builds.
const (
	TemplateBuildBuilding    = "building"
	TemplateBuildReady       = "ready"
	TemplateBuildError       = "error"
	TemplateBuildUnsupported = "unsupported"
)

// RecordTemplateBuild stores the latest state of backend's build of hash. A
// build that is building again is a new build: its created_at, the age the
// sweep rebuilds by, starts over.
func RecordTemplateBuild(db *gorm.DB, hash, backend, status, message string) error {
	build := TemplateBuild{Hash: hash, Backend: backend, Status: status, Message: message}
	updated := []string{"status", "message", "updated_at"}
	if status == TemplateBuildBuilding {
		updated = append(updated, "created_at")
	}
	if status == TemplateBuildReady {
		updated = append(updated, "script_failures") // zero: the script ran through
	}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "hash"}, {Name: "backend"}},
		DoUpdates: clause.AssignmentColumns(updated),
	}).Create(&build).Error
}

// CountScriptFailure records one more failed setup script for backend's
// build of hash.
func CountScriptFailure(db *gorm.DB, hash, backend string) error {
	return db.Model(&TemplateBuild{}).Where("hash = ? AND backend = ?", hash, backend).
		UpdateColumn("script_failures", gorm.Expr("script_failures + 1")).Error
}

// TemplateBuildsOf are the builds of a recipe, by backend.
func TemplateBuildsOf(db *gorm.DB, hash string) ([]TemplateBuild, error) {
	builds := []TemplateBuild{}
	if hash == "" {
		return builds, nil
	}
	err := db.Where("hash = ?", hash).Order("backend").Find(&builds).Error
	return builds, err
}
