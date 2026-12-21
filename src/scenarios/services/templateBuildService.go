package services

import (
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/models"
	ttDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
	ttServices "soli/formations/src/terminalTrainer/services"
)

// TemplateBuildService asks backends to build machine templates and keeps
// what they answer (models.TemplateBuild).
type TemplateBuildService struct {
	db       *gorm.DB
	builders terminalModels.ByRuntime[TemplateBuilder]
}

func NewTemplateBuildService(db *gorm.DB) *TemplateBuildService {
	return &TemplateBuildService{db: db, builders: newTemplateBuilders(db)}
}

// builderOf is the builder backend belongs to.
func (s *TemplateBuildService) builderOf(backend string) TemplateBuilder {
	return s.builders.For(terminalModels.RuntimeOfBackend(backend))
}

// RequestBuilds asks the backends its runs may use (TemplateBuilder.BackendsOf) to
// build template's recipe, and records each answer. The template's images
// must be loaded. A backend that cannot build it records why; nothing here
// fails the caller.
func (s *TemplateBuildService) RequestBuilds(template models.MachineTemplate) {
	if !template.WantsBuilds() {
		return
	}
	for _, runtime := range terminalModels.Runtimes {
		builder := s.builders.For(runtime)
		backends, err := builder.Backends()
		if err != nil {
			slog.Warn("template builds: cannot list the backends", "runtime", runtime, "template_id", template.ID, "err", err)
			continue
		}
		for _, backend := range builder.BackendsOf(template, backends) {
			s.RequestBuild(template, backend)
		}
	}
}

// MaxBuildingTemplatesPerOrg is how many of an organization's recipes may be
// building at once, whatever the number of backends building each: each
// build holds a machine at the template's size for up to 40 minutes, outside
// every plan's budget.
//
// ponytail: one platform constant; a plan field when an offer needs another.
const MaxBuildingTemplatesPerOrg = 2

// RequestBuild asks one backend to build template's recipe, and records its
// answer. A template whose organization has MaxBuildingTemplatesPerOrg builds
// in progress is left unrecorded: the sweep finds it missing and asks again.
func (s *TemplateBuildService) RequestBuild(template models.MachineTemplate, backend string) {
	if s.organizationBuildsAtCap(template.OrganizationID) {
		slog.Info("template builds: the organization has its builds in progress, this one waits for the sweep",
			"template_id", template.ID, "backend", backend)
		return
	}
	answer, err := s.builderOf(backend).RequestBuild(template, backend)
	if errors.Is(err, ErrDeclaredImageUnavailable) {
		message := "This terminal server does not offer the template's images (" + imageNames(template) + ")"
		if err := models.RecordTemplateBuild(s.db, template.RecipeHash, backend, models.TemplateBuildError, message); err != nil {
			slog.Error("template builds: cannot record a build", "hash", template.RecipeHash, "backend", backend, "err", err)
		}
		return
	}
	s.record(template.RecipeHash, backend, answer, err)
}

// organizationBuildsAtCap is whether orgID's templates have
// MaxBuildingTemplatesPerOrg builds in progress. A platform template (no
// organization) has no cap: only administrators make one.
func (s *TemplateBuildService) organizationBuildsAtCap(orgID *uuid.UUID) bool {
	if orgID == nil {
		return false
	}
	var building int64
	err := s.db.Model(&models.TemplateBuild{}).Distinct("hash").Where("status = ?", models.TemplateBuildBuilding).
		Where("hash IN (?)", s.db.Model(&models.MachineTemplate{}).Select("recipe_hash").Where("organization_id = ?", *orgID)).
		Count(&building).Error
	if err != nil {
		slog.Error("template builds: cannot count the organization's builds, this one waits", "organization_id", *orgID, "err", err)
		return true
	}
	return building >= MaxBuildingTemplatesPerOrg
}

// record keeps tt-backend's answer on backend's build of hash, counting a
// failed setup script: an error tt-backend reports as the build's state,
// not one it refused or never answered with.
func (s *TemplateBuildService) record(hash, backend string, answer ttServices.TemplateBuildStatus, err error) (status, message string) {
	status, message = buildStateOf(answer, err)
	if recordErr := models.RecordTemplateLayer(s.db, hash, backend, status, message, models.TemplateLayer(answer.Layer)); recordErr != nil {
		slog.Error("template builds: cannot record a build", "hash", hash, "backend", backend, "err", recordErr)
		return status, message
	}
	if err == nil && answer.Status == models.TemplateBuildError {
		if countErr := models.CountScriptFailure(s.db, hash, backend); countErr != nil {
			slog.Error("template builds: cannot count a failed setup script", "hash", hash, "backend", backend, "err", countErr)
		}
	}
	return status, message
}

func imageNames(template models.MachineTemplate) string {
	names := []string{}
	for _, image := range models.PreferenceOrderedImages(template.CompatibleInstanceTypes) {
		names = append(names, image.InstanceType)
	}
	return strings.Join(names, ", ")
}

// buildStateOf is the state to record from tt-backend's answer.
func buildStateOf(answer ttServices.TemplateBuildStatus, err error) (status, message string) {
	if errors.Is(err, ttServices.ErrTemplateBuildsUnsupported) {
		return models.TemplateBuildUnsupported, "This terminal server does not build templates yet: runs build the machine each time"
	}
	if errors.Is(err, ttServices.ErrTemplateBuildNotFound) {
		return models.TemplateBuildError, "The terminal server no longer holds this build: it will be built again"
	}
	if errors.Is(err, ttServices.ErrTerminalServerUnreachable) {
		return models.TemplateBuildError, "The terminal server could not be reached"
	}
	if err != nil {
		return models.TemplateBuildError, withoutAddresses(err.Error())
	}
	if answer.ErrorDetail != "" {
		return answer.Status, withoutAddresses(answer.Message + ": " + answer.ErrorDetail)
	}
	return answer.Status, withoutAddresses(answer.Message)
}

// serverAddress is a URL in tt-backend's words, which often quote Incus's.
var serverAddress = regexp.MustCompile(`https?://\S+`)

// withoutAddresses is a message a template's readers may see: no server
// address in it.
func withoutAddresses(message string) string {
	return serverAddress.ReplaceAllString(message, "[terminal server]")
}

// BuildReport is a backend's build of a recipe and, when tt-backend still
// has it, what the setup script printed.
type BuildReport struct {
	models.TemplateBuild
	Output string
}

// RefreshBuilds asks each backend that builds hash where its build stands,
// records the answer and returns it with the setup script's output. A
// backend without template builds is not asked again; one that cannot be
// reached keeps its last state.
func (s *TemplateBuildService) RefreshBuilds(hash string) ([]BuildReport, error) {
	builds, err := models.TemplateBuildsOf(s.db, hash)
	if err != nil {
		return nil, err
	}
	reports := make([]BuildReport, 0, len(builds))
	for _, build := range builds {
		reports = append(reports, s.refreshBuild(build))
	}
	return reports, nil
}

// PrintedOutput is what the setup script printed when backend built hash
// (the end of it, as tt-backend keeps it); "" when tt-backend cannot say.
func (s *TemplateBuildService) PrintedOutput(hash, backend string) string {
	answer, err := s.builderOf(backend).ReadBuild(backend, hash)
	if err != nil {
		slog.Warn("template builds: cannot read a build's output", "hash", hash, "backend", backend, "err", err)
		return ""
	}
	return answer.Output
}

func (s *TemplateBuildService) refreshBuild(build models.TemplateBuild) BuildReport {
	if build.Status == models.TemplateBuildUnsupported {
		return BuildReport{TemplateBuild: build}
	}
	answer, err := s.builderOf(build.Backend).ReadBuild(build.Backend, build.Hash)
	if err != nil && !errors.Is(err, ttServices.ErrTemplateBuildNotFound) && !errors.Is(err, ttServices.ErrTemplateBuildsUnsupported) {
		slog.Warn("template builds: cannot read a build", "hash", build.Hash, "backend", build.Backend, "err", err)
		return BuildReport{TemplateBuild: build}
	}
	build.Status, build.Message = s.record(build.Hash, build.Backend, answer, err)
	return BuildReport{TemplateBuild: build, Output: answer.Output}
}

// templateBuildToUse is the build a run of template on backend copies its
// machine from: the template asks for builds and backend's build of its
// recipe is ready; "" otherwise. Runs use a ready build whatever the platform
// switch says. A build is the machine with its setup script run as a run
// runs it, without the run's lab context: a run that carries such context
// never copies one (RunNeedsUncachedSetup, checked by StartMachineSession and
// StartLabRun).
// One owner for every run: a lab's machine, or each machine of a lab run.
func templateBuildToUse(db *gorm.DB, template *models.MachineTemplate, backend string) string {
	if template == nil || !template.WantsBuilds() || backend == "" {
		return ""
	}
	capabilities := terminalModels.RuntimeCapabilities(terminalModels.RuntimeOfBackend(backend), true)
	// A runtime that boots image layers boots a template's own layers
	// (MachineLayers) under its build, which was made without them
	// (browserTemplateBuilder.BackendsOf): such a run runs the script instead.
	if !capabilities.TemplateBuilds || (capabilities.ImageLayers && template.HasMachineLayers()) {
		return ""
	}
	ready, err := models.ReadyTemplateBuild(db, template.RecipeHash, backend)
	if err != nil {
		slog.Warn("template builds: cannot read a build, the run builds its machine", "hash", template.RecipeHash, "backend", backend, "err", err)
		return ""
	}
	if ready == nil {
		return ""
	}
	return template.RecipeHash
}

// RunNeedsUncachedSetup says a run of lab carries context a template build
// cannot have, so it builds its machine rather than copy a build: what its
// machine rules out for every run (WhyRunsCannotCopyABuild), crash traps
// (its setup gets the flags), or a lexicon for the run's language (written
// before the setup script). locale "" is the lab's default, as for the run.
func RunNeedsUncachedSetup(db *gorm.DB, lab *models.Scenario, locale string) bool {
	if lab == nil || lab.MainTemplate() == nil {
		return true // nothing to find a build of
	}
	if lab.CrashTraps || lab.MainTemplate().WhyRunsCannotCopyABuild() != "" {
		return true
	}
	if lab.ID == uuid.Nil {
		return false // a run of no lab, a test boot: no lexicon
	}
	install, err := lexiconInstall(db, lab.ID, locale)
	return err != nil || install != ""
}

// BuildForRun is the build the main machine of a run of lab in locale starts
// from on backend: its template's (templateBuildToUse), unless the run carries
// what a build cannot have (RunNeedsUncachedSetup); "" when there is none.
func BuildForRun(db *gorm.DB, lab *models.Scenario, locale, backend string) string {
	if RunNeedsUncachedSetup(db, lab, locale) {
		return ""
	}
	return templateBuildToUse(db, lab.MainTemplate(), backend)
}

// composedSessionStarter is the part of the terminal service that starts a
// run's container.
type composedSessionStarter interface {
	StartComposedSession(userID string, input ttDto.CreateComposedSessionInput, planInterface any) (*ttDto.TerminalSessionResponse, error)
}

// StartMachineSession starts the container of a run of lab in locale:
// copied from its machine's build on the input's backend when one is ready
// (templateBuildToUse) and the run carries nothing a build cannot have
// (RunNeedsUncachedSetup); built from the distribution otherwise. A build
// tt-backend no longer holds is forgotten, asked for again, and the run
// starts without it.
func StartMachineSession(db *gorm.DB, starter composedSessionStarter, userID string, lab *models.Scenario, locale string, input ttDto.CreateComposedSessionInput, plan any) (*ttDto.TerminalSessionResponse, error) {
	input.TemplateBuild = BuildForRun(db, lab, locale, input.Backend)
	session, err := starter.StartComposedSession(userID, input, plan)
	if input.TemplateBuild == "" || !errors.Is(err, ttServices.ErrTemplateBuildMissing) {
		return session, err
	}
	forgetLostBuild(db, *lab.MainTemplate(), input.Backend)
	input.TemplateBuild = ""
	return starter.StartComposedSession(userID, input, plan)
}

// labRunStarter is the part of the terminal service that starts a lab run.
type labRunStarter interface {
	StartLabRun(userID string, run ttDto.LabRunInput, plan *paymentModels.SubscriptionPlan) (*ttDto.TerminalSessionResponse, error)
}

// StartLabRun starts run, the lab run of lab in locale, each machine copied
// from its build as StartMachineSession copies a lone machine. tt-backend
// missing a build starts the whole run again without builds, and forgets the
// build its refusal names (forgetBuildsNamedIn).
func StartLabRun(db *gorm.DB, starter labRunStarter, userID string, lab *models.Scenario, locale string, run ttDto.LabRunInput, plan *paymentModels.SubscriptionPlan) (*ttDto.TerminalSessionResponse, error) {
	run.Machines = slices.Clone(run.Machines)
	copied := copyLabMachineBuilds(db, lab, locale, run.Machines)
	session, err := starter.StartLabRun(userID, run, plan)
	if len(copied) == 0 || !errors.Is(err, ttServices.ErrTemplateBuildMissing) {
		return session, err
	}
	forgetBuildsNamedIn(db, err, copied, run.Machines)
	for i := range copied {
		run.Machines[i].Session.TemplateBuild = ""
	}
	return starter.StartLabRun(userID, run, plan)
}

// forgetBuildsNamedIn forgets, once each, the builds of copied that
// tt-backend's refusal names as lost. Its other builds stay ready: they serve
// lone runs too, and nothing asks for them again while the platform switch is
// off (forgetLostBuild).
func forgetBuildsNamedIn(db *gorm.DB, refusal error, copied map[int]models.MachineTemplate, machines []ttDto.LabRunMachine) {
	forgotten := map[string]bool{}
	for i, template := range copied {
		if forgotten[template.RecipeHash] || !strings.Contains(refusal.Error(), template.RecipeHash) {
			continue
		}
		forgotten[template.RecipeHash] = true
		forgetLostBuild(db, template, machines[i].Session.Backend)
	}
}

// copyLabMachineBuilds names on each of machines the build it copies, by the
// rules of a lone machine (RunNeedsUncachedSetup, templateBuildToUse), and
// returns the template of each machine that copies one, by machine index.
func copyLabMachineBuilds(db *gorm.DB, lab *models.Scenario, locale string, machines []ttDto.LabRunMachine) map[int]models.MachineTemplate {
	copied := map[int]models.MachineTemplate{}
	for i := range machines {
		index := slices.IndexFunc(lab.Machines, func(m models.ScenarioMachine) bool { return m.Name == machines[i].Name })
		if index < 0 {
			continue
		}
		view := labMachineView(lab, lab.Machines[index])
		session := &machines[i].Session
		session.TemplateBuild = BuildForRun(db, &view, locale, session.Backend)
		if session.TemplateBuild != "" {
			copied[i] = *view.MainTemplate()
		}
	}
	return copied
}

// forgetLostBuild records that backend lost its build of template's recipe
// and, while the platform switch is on, asks for it again in the background.
//
// A run that loaded the template just before an edit may get a 409
// template_build_missing; it then records the build as lost and requests a
// recipe nobody needs any more — the next sweep deletes it.
func forgetLostBuild(db *gorm.DB, template models.MachineTemplate, backend string) {
	if err := models.RecordTemplateBuild(db, template.RecipeHash, backend, models.TemplateBuildError,
		"The terminal server lost this build: runs build the machine until it is built again"); err != nil {
		slog.Error("template builds: cannot record a lost build", "hash", template.RecipeHash, "backend", backend, "err", err)
	}
	if ttServices.MachineTemplatesEnabled(db) {
		go NewTemplateBuildService(db).RequestBuild(template, backend)
	}
}

// unusedTemplateBuildRetention is how long a template nobody uses keeps its
// builds. A build is a copy of the machine's disk on every backend: a
// template no run has used for this long frees that disk, and keeps its row.
// A save or a run makes it used again, and the next sweep rebuilds it.
const unusedTemplateBuildRetention = 30 * 24 * time.Hour

// templatesNeedingBuilds is the one answer to "is this build still needed":
// a live template that asks for builds (neededRecipe) and was used within
// unusedTemplateBuildRetention (templateUsedSince). Labs run only on live
// templates, and a frozen copy keeps its original's recipe and Prebuild, so
// a recipe stays needed while any template holding it is.
func templatesNeedingBuilds(db *gorm.DB) (*gorm.DB, error) {
	var askers []models.MachineTemplate
	if err := db.Select("id", "updated_at").Where(neededRecipe).Find(&askers).Error; err != nil {
		return nil, err
	}
	since := time.Now().Add(-unusedTemplateBuildRetention)
	used := []uuid.UUID{}
	for _, template := range askers {
		recent, err := templateUsedSince(db, template, since)
		if err != nil {
			return nil, err
		}
		if recent {
			used = append(used, template.ID)
		}
	}
	// An empty list matches no template: every build is then unneeded.
	return db.Session(&gorm.Session{NewDB: true}).Model(&models.MachineTemplate{}).Where("id IN ?", used), nil
}

// templateUsedSince says whether template was written, or a run of a lab on
// it started (models.LastRunOn, the one answer to "when was it last used"),
// at or after since. A template just saved counts as used: its build is not
// freed before a first run.
func templateUsedSince(db *gorm.DB, template models.MachineTemplate, since time.Time) (bool, error) {
	if !template.UpdatedAt.Before(since) {
		return true, nil
	}
	lastRun, err := models.LastRunOn(db, template.ID)
	return lastRun != nil && !lastRun.Before(since), err
}

// neededRecipe is a live template that asks for builds of its recipe: the
// SQL form of MachineTemplate.WantsBuilds, kept in step with it.
var neededRecipe = clause.Expr{SQL: "prebuild = ? AND setup_script <> '' AND recipe_hash <> ''", Vars: []any{true}}

// SweepBuilds keeps the builds in line with the templates that ask for them:
// it deletes the builds no live template asks for (on the terminal server
// first, then their record; a build still running waits for the next sweep),
// then forgets the builds of removed backends and, while the platform switch
// is on, rebuilds those older than buildMaxAge and asks
// every connected backend for each recipe a template asks for and it lacks,
// or failed more than an hour ago. That catches what no save asked for: a
// lab-side edit, a re-import, a backend connected later. A runtime whose
// backends cannot be listed keeps its builds, and the others are swept.
func (s *TemplateBuildService) SweepBuilds() {
	s.deleteUnneededBuilds()
	for _, runtime := range terminalModels.Runtimes {
		backends, err := s.builders.For(runtime).Backends()
		if err != nil {
			slog.Warn("template builds: cannot list the backends", "runtime", runtime, "err", err)
			continue
		}
		s.sweepRuntime(runtime, backends)
	}
}

func (s *TemplateBuildService) sweepRuntime(runtime string, backends []ttDto.BackendInfo) {
	s.dropBuildsOfRemovedBackends(runtime, backends)
	if ttServices.MachineTemplatesEnabled(s.db) {
		s.deleteOutdatedBuilds(runtime)
		s.requestMissingBuilds(s.builders.For(runtime), backends)
	}
}

// buildsOf are the builds runtime's backends hold, among those query selects.
func (s *TemplateBuildService) buildsOf(runtime string, query ...any) ([]models.TemplateBuild, error) {
	var builds []models.TemplateBuild
	err := s.db.Find(&builds, query...).Error
	return slices.DeleteFunc(builds, func(b models.TemplateBuild) bool {
		return terminalModels.RuntimeOfBackend(b.Backend) != runtime
	}), err
}

// RefreshRunningBuilds reads where the running builds stand, so that runs use
// one soon after it is ready: nothing else asks, unless an author opens the
// template. Nothing running asks nobody.
func (s *TemplateBuildService) RefreshRunningBuilds() {
	var running []models.TemplateBuild
	if err := s.db.Where("status = ?", models.TemplateBuildBuilding).Find(&running).Error; err != nil {
		slog.Error("template builds: cannot list the running builds", "err", err)
		return
	}
	for _, build := range running {
		s.refreshBuild(build)
	}
}

// buildMaxAge is how long a build serves runs before the sweep rebuilds it:
// a build is a snapshot, and the security updates of its packages reach the
// runs that copy it only through a new one.
const buildMaxAge = 30 * 24 * time.Hour

// deleteOutdatedBuilds deletes the ready builds older than buildMaxAge, for
// requestMissingBuilds to ask for anew.
func (s *TemplateBuildService) deleteOutdatedBuilds(runtime string) {
	outdated, err := s.buildsOf(runtime, "status = ? AND created_at < ?", models.TemplateBuildReady, time.Now().Add(-buildMaxAge))
	if err != nil {
		slog.Error("template builds: cannot list the outdated builds", "err", err)
		return
	}
	for _, build := range outdated {
		s.deleteBuild(build)
	}
}

// dropBuildsOfRemovedBackends forgets the builds of backends runtime no
// longer has, connected or not: there is nobody left to ask.
func (s *TemplateBuildService) dropBuildsOfRemovedBackends(runtime string, backends []ttDto.BackendInfo) {
	if len(backends) == 0 {
		return // an empty answer is more likely a misconfigured server than none
	}
	known := make([]string, 0, len(backends))
	for _, backend := range backends {
		known = append(known, backend.ID)
	}
	removed, err := s.buildsOf(runtime, "backend NOT IN ?", known)
	if err == nil && len(removed) > 0 {
		err = s.db.Unscoped().Delete(&removed).Error
	}
	if err != nil {
		slog.Error("template builds: cannot drop the builds of removed backends", "runtime", runtime, "err", err)
	}
}

// deleteUnneededBuilds deletes the builds no live template asks for. A copy
// in progress when the sweep deletes its source build fails that run with no
// fallback; the sweep only deletes builds no template with Prebuild still
// needs, so this only hits runs racing a recipe change.
func (s *TemplateBuildService) deleteUnneededBuilds() {
	needed, err := templatesNeedingBuilds(s.db)
	if err != nil {
		slog.Error("template builds: cannot tell the needed recipes, nothing deleted", "err", err)
		return
	}
	var unneeded []models.TemplateBuild
	if err := s.db.Where("hash NOT IN (?)", needed.Select("recipe_hash")).Find(&unneeded).Error; err != nil {
		slog.Error("template builds: cannot list the unneeded builds", "err", err)
		return
	}
	for _, build := range unneeded {
		s.deleteBuild(build)
	}
}

// failedBuildRetryAfter is how long a failed build waits before the sweep
// asks for it again: long enough not to hammer a backend with a script that
// fails, short enough that a backend outage heals by itself.
const failedBuildRetryAfter = time.Hour

// requestMissingBuilds asks each backend a needed recipe may be built on
// (builder.BackendsOf) for it when it has no build of it, or one that failed
// or was unsupported over failedBuildRetryAfter ago.
func (s *TemplateBuildService) requestMissingBuilds(builder TemplateBuilder, backends []ttDto.BackendInfo) {
	needed, err := templatesNeedingBuilds(s.db)
	if err != nil {
		slog.Error("template builds: cannot tell the needed recipes, nothing requested", "err", err)
		return
	}
	var templates []models.MachineTemplate
	if err := needed.Preload("CompatibleInstanceTypes").Find(&templates).Error; err != nil {
		slog.Error("template builds: cannot list the needed recipes", "err", err)
		return
	}
	// Templates sharing a recipe share their builds: the answer kept for the
	// first is no longer missing for the next. Each is looked at all the same,
	// since one may be built where the other is not (marked for the browser).
	for _, template := range templates {
		for _, backend := range builder.BackendsOf(template, backends) {
			if s.buildMissing(template.RecipeHash, backend) {
				s.RequestBuild(template, backend)
			}
		}
	}
}

func (s *TemplateBuildService) buildMissing(hash, backend string) bool {
	var build models.TemplateBuild
	err := s.db.Where("hash = ? AND backend = ?", hash, backend).First(&build).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true
	}
	if err != nil || build.Status == models.TemplateBuildReady || build.Status == models.TemplateBuildBuilding {
		return false
	}
	// A failed build, or a backend that could not build templates and may
	// have been upgraded since.
	return time.Since(build.UpdatedAt) > retryAfter(build)
}

// failingScriptRetryAfter is how long a recipe whose setup script failed
// scriptFailuresBeforeBackoff builds in a row waits: its author has to fix
// it, and an hourly build would only fail again.
const (
	failingScriptRetryAfter     = 24 * time.Hour
	scriptFailuresBeforeBackoff = 3
)

func retryAfter(build models.TemplateBuild) time.Duration {
	if build.ScriptFailures >= scriptFailuresBeforeBackoff {
		return failingScriptRetryAfter
	}
	return failedBuildRetryAfter
}

func (s *TemplateBuildService) deleteBuild(build models.TemplateBuild) {
	if build.Status != models.TemplateBuildUnsupported {
		err := s.builderOf(build.Backend).DeleteBuild(build.Backend, build.Hash)
		if err != nil && !errors.Is(err, ttServices.ErrTemplateBuildsUnsupported) {
			slog.Info("template builds: an unneeded build stays for now", "hash", build.Hash, "backend", build.Backend, "err", err)
			return
		}
	}
	if err := s.db.Unscoped().Delete(&build).Error; err != nil {
		slog.Error("template builds: cannot delete a build record", "hash", build.Hash, "backend", build.Backend, "err", err)
	}
}
