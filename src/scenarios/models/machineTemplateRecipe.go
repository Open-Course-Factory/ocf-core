package models

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"soli/formations/src/payment/catalog"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// machineRecipe is what a template build bakes into the machine: the
// distribution it starts from (the images, in preference order, and the OS
// type that picks one when none is named), container or VM, the features
// attached while it is built, the setup script and the console user it is
// told about, its size, and its organization. Everything else a run applies itself on the
// copied machine: its hostname, prompt, the learner's browser settings,
// interfaces, and the extra disks, which every run gets empty.
type machineRecipe struct {
	Images           []recipeImage `json:"images"`
	OsType           string        `json:"os_type"`
	InstanceKind     string        `json:"instance_kind"`
	BuildFeatures    []string      `json:"build_features"`
	RequiredFeatures []string      `json:"required_features"`
	SetupScript      string        `json:"setup_script"`
	// SessionUser is in the setup script's environment (OCF_SESSION_USER).
	SessionUser *int `json:"session_user"`
	// Size is the build's. tt-backend's ready marker ignores it, so the hash
	// is what keeps two sizes of one machine apart.
	Size string `json:"size"`
	// OrganizationID keeps each organization's builds its own: a build holds
	// what its script fetched, which may be the organization's own material,
	// so another organization's identical recipe never copies it.
	OrganizationID *uuid.UUID `json:"organization_id"`
}

type recipeImage struct {
	InstanceType string `json:"instance_type"`
	OsType       string `json:"os_type"`
}

// ComputeRecipeHash is the recipe's hash: 16 lowercase hex characters, the
// name tt-backend gives a build. The images must be loaded. An unreadable
// feature list counts as none, as the run itself reads it.
func (t MachineTemplate) ComputeRecipeHash() string {
	recipe := machineRecipe{
		OsType:         t.OsType,
		InstanceKind:   t.InstanceKind,
		SetupScript:    recipeScript(t.SetupScript),
		SessionUser:    t.SessionUser,
		Size:           catalog.NormalizeSizeKey(t.InstanceType),
		OrganizationID: t.OrganizationID,
	}
	for _, image := range PreferenceOrderedImages(t.CompatibleInstanceTypes) {
		recipe.Images = append(recipe.Images, recipeImage{InstanceType: image.InstanceType, OsType: image.OsType})
	}
	buildFeatures, _ := t.GetBuildFeatures()
	requiredFeatures, _ := t.GetRequiredFeatures()
	recipe.BuildFeatures = sortedFeatures(buildFeatures)
	recipe.RequiredFeatures = sortedFeatures(requiredFeatures)
	encoded, _ := json.Marshal(recipe) // a struct of strings always encodes
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:8])
}

// recipeScript is the setup script as a build bakes it: as a run executes
// it (ScriptAsRun), so a change to what the platform adds to every script
// is a new recipe. No script stays none.
func recipeScript(script string) string {
	if script == "" {
		return ""
	}
	return ScriptAsRun(script)
}

// WantsBuilds is a template whose runs copy a build of its recipe: prebuild
// on, and a setup script to bake in (without one, a copy boots no faster).
// Its SQL form is neededRecipe in the template build service: keep the two
// in step.
func (t MachineTemplate) WantsBuilds() bool {
	return t.Prebuild && t.SetupScript != "" && t.RecipeHash != ""
}

// RunLocaleEnv names the language a run's world is built in, in its
// scripts' environment.
const RunLocaleEnv = "OCF_LANG"

// A build keeps the disk as the setup script leaves it when it exits, not
// what the script left running, and it runs under the hostname tpl-<hash>.
// These spot a script whose run would differ from a copy of its build; a
// heuristic, so it errs towards building the machine each time.
var (
	// startsBackgroundWork: systemd-run, nohup, setsid, or a command ended
	// with a single & (not &&).
	startsBackgroundWork = regexp.MustCompile(`\b(systemd-run|nohup|setsid)\b|(^|[^&])&[ \t]*($|;|\n)`)
	// usesDataMount: /data itself, which persistent runs mount fresh.
	usesDataMount = regexp.MustCompile(`(^|[\s"'=:])/data(/|\b)`)
	// readsHostname: $(hostname…) or `hostname…`.
	readsHostname = regexp.MustCompile("\\$\\(hostname|`hostname")
)

// WhyRunsCannotCopyABuild says why no run of the template can copy a build
// of it, "" when runs can. A run's lab may add reasons of its own
// (RunNeedsUncachedSetup).
//
// ocf-front's prebuild refusal mapping words these reasons by the one
// keyword each holds ("disk", "OCF_LANG", "background", "/data",
// "hostname"): keep the two in step, one keyword per reason.
func (t MachineTemplate) WhyRunsCannotCopyABuild() string {
	script := t.SetupScript
	if len(t.Disks) > 0 {
		return "its extra disks are empty in every run, and its setup script may fill them"
	}
	if strings.Contains(script, RunLocaleEnv) {
		return "its setup script reads the run's language (" + RunLocaleEnv + ")"
	}
	if startsBackgroundWork.MatchString(script) {
		return "its setup script starts background work, which a build does not keep"
	}
	if usesDataMount.MatchString(script) {
		return "its setup script uses /data, which persistent runs mount fresh"
	}
	if readsHostname.MatchString(script) {
		return "its setup script reads the hostname, which a build has as tpl-<hash>"
	}
	return ""
}

// prebuildProblem refuses prebuild on a template no run can copy a build of.
func prebuildProblem(t MachineTemplate) string {
	if !t.Prebuild {
		return ""
	}
	if why := t.WhyRunsCannotCopyABuild(); why != "" {
		return "prebuild: no run of this machine can copy a build: " + why
	}
	return ""
}

// sortedFeatures is a feature list as the recipe holds it: sorted, and
// never nil, so that "" and "[]" are one recipe.
func sortedFeatures(features []string) []string {
	sorted := append([]string{}, features...)
	slices.Sort(sorted)
	return sorted
}

// AfterCreate stores the new template's recipe hash, once its images are
// saved with it. One that has its hash is not new: saving a machine goes
// through here for the template it names, whose images may not be loaded.
func (t *MachineTemplate) AfterCreate(tx *gorm.DB) error {
	if t.RecipeHash != "" {
		return nil
	}
	t.RecipeHash = t.ComputeRecipeHash()
	return tx.Model(t).UpdateColumn("recipe_hash", t.RecipeHash).Error
}

// RefreshRecipeHash recomputes the stored recipe hash of a template after a
// write that may have changed its recipe: its columns or its images.
func RefreshRecipeHash(tx *gorm.DB, templateID uuid.UUID) error {
	var template MachineTemplate
	if err := tx.Preload("CompatibleInstanceTypes").First(&template, "id = ?", templateID).Error; err != nil {
		return err
	}
	hash := template.ComputeRecipeHash()
	if hash == template.RecipeHash {
		return nil
	}
	return tx.Model(&template).UpdateColumn("recipe_hash", hash).Error
}
