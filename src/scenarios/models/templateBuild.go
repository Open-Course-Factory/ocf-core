package models

import (
	"slices"
	"strings"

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
	// Layer is what a ready build for the learner's browser is; empty for a
	// server's, which keeps its own.
	Layer TemplateLayer `gorm:"embedded;embeddedPrefix:layer_" json:"-"`
}

// TemplateLayer is an image layer holding what a template's setup script
// leaves on a machine's disk: the file's path under the layers' address, its
// bytes, and the images it fits (the base, then the layers under it), each by
// the first 16 characters of its SHA-256.
type TemplateLayer struct {
	File string   `gorm:"type:varchar(255);not null;default:''"`
	Size int64    `gorm:"not null;default:0"`
	On   []string `gorm:"type:text;serializer:json"`
	// SHA256 is the layer's whole SHA-256, hex, which the page checks the
	// bytes against before it mounts them: the bucket is writable by the
	// build service's key. Empty from a service that does not give it.
	SHA256 string `gorm:"column:sha256;type:varchar(64);not null;default:''"`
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
	return RecordTemplateLayer(db, hash, backend, status, message, TemplateLayer{})
}

// RecordTemplateLayer is RecordTemplateBuild for a build that is a layer.
func RecordTemplateLayer(db *gorm.DB, hash, backend, status, message string, layer TemplateLayer) error {
	build := TemplateBuild{Hash: hash, Backend: backend, Status: status, Message: message, Layer: layer}
	updated := []string{"status", "message", "updated_at", "layer_file", "layer_size", "layer_on", "layer_sha256"}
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

// ReadyTemplateBuild is the build of hash a machine on backend uses, nil when
// none is ready: backend's own, or the newest of its stacks (browser/<stack>),
// since two may be ready until the sweep drops the older.
func ReadyTemplateBuild(db *gorm.DB, hash, backend string) (*TemplateBuild, error) {
	var ready []TemplateBuild
	if err := db.Where("hash = ? AND status = ?", hash, TemplateBuildReady).Order("created_at DESC").Find(&ready).Error; err != nil {
		return nil, err
	}
	for i := range ready {
		if ready[i].Backend == backend || strings.HasPrefix(ready[i].Backend, backend+"/") {
			return &ready[i], nil
		}
	}
	return nil, nil
}

// TemplateBuildsOf are the builds of a recipe, by backend.
func TemplateBuildsOf(db *gorm.DB, hash string) ([]TemplateBuild, error) {
	builds, err := TemplateBuildsOfRecipes(db, []string{hash})
	if builds[hash] == nil {
		return []TemplateBuild{}, err
	}
	return builds[hash], err
}

// TemplateBuildsOfRecipes are the builds of several recipes, by recipe hash
// then backend, in one query. An empty hash names no recipe.
func TemplateBuildsOfRecipes(db *gorm.DB, hashes []string) (map[string][]TemplateBuild, error) {
	byRecipe := map[string][]TemplateBuild{}
	hashes = slices.DeleteFunc(slices.Clone(hashes), func(hash string) bool { return hash == "" })
	if len(hashes) == 0 {
		return byRecipe, nil
	}
	var builds []TemplateBuild
	err := db.Where("hash IN ?", hashes).Order("backend").Find(&builds).Error
	for _, build := range builds {
		byRecipe[build.Hash] = append(byRecipe[build.Hash], build)
	}
	return byRecipe, err
}
