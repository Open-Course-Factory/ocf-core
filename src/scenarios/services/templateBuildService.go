package services

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"soli/formations/src/payment/catalog"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"
	ttDto "soli/formations/src/terminalTrainer/dto"
	ttServices "soli/formations/src/terminalTrainer/services"
)

// TemplateBuildService asks backends to build machine templates and keeps
// what they answer (models.TemplateBuild).
type TemplateBuildService struct {
	db *gorm.DB
	tt ttServices.TerminalTrainerService
}

func NewTemplateBuildService(db *gorm.DB) *TemplateBuildService {
	return &TemplateBuildService{db: db, tt: ttServices.NewTerminalTrainerService(db)}
}

// RequestBuilds asks the backends its runs may use (backendsToBuildOn) to
// build template's recipe, and records each answer. The template's images
// must be loaded. A backend that cannot build it records why; nothing here
// fails the caller.
func (s *TemplateBuildService) RequestBuilds(template models.MachineTemplate) {
	if !template.WantsBuilds() {
		return
	}
	backends, err := s.tt.GetBackends()
	if err != nil {
		slog.Warn("template builds: cannot list the backends", "template_id", template.ID, "err", err)
		return
	}
	for _, backend := range s.backendsToBuildOn(template, backends) {
		s.RequestBuild(template, backend)
	}
}

// backendsToBuildOn are the connected backends a run of template may start
// on: those its organization's policy allows, read with its author's plan
// as a session's is (BackendPolicyFor). A public template's runs come from
// every organization, so every connected backend builds it.
func (s *TemplateBuildService) backendsToBuildOn(template models.MachineTemplate, backends []ttDto.BackendInfo) []string {
	allowed := func(string) bool { return true }
	if !template.IsPublic {
		plan, _ := s.authorsPlan(template) // none: the system default's policy
		policy, err := s.tt.BackendPolicyFor(template.OrganizationID, plan)
		if err != nil {
			slog.Warn("template builds: cannot read the backend policy", "template_id", template.ID, "err", err)
			return nil
		}
		allowed = func(id string) bool { return slices.Contains(policy.Allowed, id) }
	}
	var targets []string
	for _, backend := range backends {
		if backend.Connected && allowed(backend.ID) {
			targets = append(targets, backend.ID)
		}
	}
	return targets
}

// RequestBuild asks one backend to build template's recipe, and records its
// answer.
func (s *TemplateBuildService) RequestBuild(template models.MachineTemplate, backend string) {
	answer, err := s.requestBuild(template, backend)
	if errors.Is(err, ErrDeclaredImageUnavailable) {
		message := "This terminal server does not offer the template's images (" + imageNames(template) + ")"
		if err := models.RecordTemplateBuild(s.db, template.RecipeHash, backend, models.TemplateBuildError, message); err != nil {
			slog.Error("template builds: cannot record a build", "hash", template.RecipeHash, "backend", backend, "err", err)
		}
		return
	}
	s.record(template.RecipeHash, backend, answer, err)
}

func (s *TemplateBuildService) requestBuild(template models.MachineTemplate, backend string) (ttServices.TemplateBuildStatus, error) {
	request, err := s.buildRequest(template, backend)
	if err != nil {
		return ttServices.TemplateBuildStatus{}, err
	}
	return s.tt.RequestTemplateBuild(backend, request)
}

// record keeps tt-backend's answer on backend's build of hash, counting a
// failed setup script: an error tt-backend reports as the build's state,
// not one it refused or never answered with.
func (s *TemplateBuildService) record(hash, backend string, answer ttServices.TemplateBuildStatus, err error) (status, message string) {
	status, message = buildStateOf(answer, err)
	if recordErr := models.RecordTemplateBuild(s.db, hash, backend, status, message); recordErr != nil {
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

// buildRequest is template's recipe on backend: the distribution, size and
// features a run of it would get there (resolveDistribution), with its build
// features too, since the build is when they are needed.
func (s *TemplateBuildService) buildRequest(template models.MachineTemplate, backend string) (ttServices.TemplateBuildRequest, error) {
	distributions, err := s.tt.GetDistributions(backend)
	if err != nil {
		slog.Warn("template builds: cannot read the backend's distributions", "backend", backend, "err", err)
		return ttServices.TemplateBuildRequest{}, ttServices.ErrTerminalServerUnreachable
	}
	sizes, _ := s.tt.GetCatalogSizes() // none: resolveDistribution passes the size through
	distribution, size, features, err := resolveDistribution(models.Scenario{Machines: models.MainMachineOn(&template)}, distributions, sizes)
	if err != nil {
		return ttServices.TemplateBuildRequest{}, err
	}
	// Build features are left out of the plan check, as a session's are.
	if err := s.checkAuthorsPlanAllows(template, distribution, backend, size, features); err != nil {
		return ttServices.TemplateBuildRequest{}, err
	}
	buildFeatures, _ := template.GetBuildFeaturesMap()
	if features == nil {
		features = map[string]bool{}
	}
	maps.Copy(features, buildFeatures)
	return ttServices.TemplateBuildRequest{
		Hash:         template.RecipeHash,
		Distribution: distribution,
		InstanceKind: sessionInstanceKind(template.InstanceKind),
		Size:         catalog.NormalizeSizeKey(size),
		Features:     features,
		Script:       models.ScriptAsRun(template.SetupScript),
		Env:          provisioningEnv(&models.Scenario{Machines: models.MainMachineOn(&template)}, ""),
	}, nil
}

// errAuthorsPlanRefuses is a build its author's own session would be refused.
var errAuthorsPlanRefuses = errors.New("the template author's plan does not allow this machine")

// checkAuthorsPlanAllows refuses a build its author could not run as a
// session in the template's organization: a build is a session on the
// author's behalf, so the session path's plan checks hold for it too. A
// public template is the platform's, authored by administrators: no plan
// bounds it.
func (s *TemplateBuildService) checkAuthorsPlanAllows(template models.MachineTemplate, distribution, backend, size string, features map[string]bool) error {
	if template.IsPublic {
		return nil
	}
	plan, err := s.authorsPlan(template)
	if err != nil {
		return err
	}
	options, err := s.tt.GetSessionOptions(plan, distribution, backend)
	if err != nil {
		slog.Warn("template builds: cannot read the session options", "backend", backend, "err", err)
		return ttServices.ErrTerminalServerUnreachable
	}
	if err := ttServices.CheckCompositionAllowed(options, size, features); err != nil {
		return fmt.Errorf("%w: %v", errAuthorsPlanRefuses, err)
	}
	return nil
}

// authorsPlan is the template author's effective plan in its organization.
func (s *TemplateBuildService) authorsPlan(template models.MachineTemplate) (*paymentModels.SubscriptionPlan, error) {
	if template.CreatedByID == "" {
		return nil, fmt.Errorf("%w: it has no author left to build it for", errAuthorsPlanRefuses)
	}
	result, err := paymentServices.NewEffectivePlanService(s.db).GetUserEffectivePlan(template.CreatedByID, template.OrganizationID)
	if err != nil || result.Plan == nil {
		return nil, fmt.Errorf("%w: no plan found", errAuthorsPlanRefuses)
	}
	return result.Plan, nil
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
	answer, err := s.tt.GetTemplateBuild(backend, hash)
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
	answer, err := s.tt.GetTemplateBuild(build.Backend, build.Hash)
	if err != nil && !errors.Is(err, ttServices.ErrTemplateBuildNotFound) && !errors.Is(err, ttServices.ErrTemplateBuildsUnsupported) {
		slog.Warn("template builds: cannot read a build", "hash", build.Hash, "backend", build.Backend, "err", err)
		return BuildReport{TemplateBuild: build}
	}
	build.Status, build.Message = s.record(build.Hash, build.Backend, answer, err)
	return BuildReport{TemplateBuild: build, Output: answer.Output}
}

// templateBuildToUse is the build a run of template on backend copies its
// container from: the template asks for builds and backend's build of its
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
	var ready int64
	err := db.Model(&models.TemplateBuild{}).
		Where("hash = ? AND backend = ? AND status = ?", template.RecipeHash, backend, models.TemplateBuildReady).Count(&ready).Error
	if err != nil {
		slog.Warn("template builds: cannot read a build, the run builds its machine", "hash", template.RecipeHash, "backend", backend, "err", err)
		return ""
	}
	if ready == 0 {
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
	if !RunNeedsUncachedSetup(db, lab, locale) {
		input.TemplateBuild = templateBuildToUse(db, lab.MainTemplate(), input.Backend)
	}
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
		if RunNeedsUncachedSetup(db, &view, locale) {
			continue
		}
		session := &machines[i].Session
		session.TemplateBuild = templateBuildToUse(db, view.MainTemplate(), session.Backend)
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
// then forgets the builds of removed backends, reads where the running ones
// stand (nothing else does unless an author opens the template), and, while
// the platform switch is on, rebuilds those older than buildMaxAge and asks
// every connected backend for each recipe a template asks for and it lacks,
// or failed more than an hour ago. That catches what no save asked for: a
// lab-side edit, a re-import, a backend connected later.
func (s *TemplateBuildService) SweepBuilds() {
	s.deleteUnneededBuilds()
	backends, err := s.tt.GetBackends()
	if err != nil {
		slog.Warn("template builds: cannot list the backends", "err", err)
		return
	}
	s.dropBuildsOfRemovedBackends(backends)
	s.refreshRunningBuilds()
	if ttServices.MachineTemplatesEnabled(s.db) {
		s.deleteOutdatedBuilds()
		s.requestMissingBuilds(backends)
	}
}

func (s *TemplateBuildService) refreshRunningBuilds() {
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
func (s *TemplateBuildService) deleteOutdatedBuilds() {
	var outdated []models.TemplateBuild
	if err := s.db.Where("status = ? AND created_at < ?", models.TemplateBuildReady, time.Now().Add(-buildMaxAge)).Find(&outdated).Error; err != nil {
		slog.Error("template builds: cannot list the outdated builds", "err", err)
		return
	}
	for _, build := range outdated {
		s.deleteBuild(build)
	}
}

// dropBuildsOfRemovedBackends forgets the builds of backends the terminal
// server no longer has, connected or not: there is no server left to ask.
func (s *TemplateBuildService) dropBuildsOfRemovedBackends(backends []ttDto.BackendInfo) {
	if len(backends) == 0 {
		return // an empty answer is more likely a misconfigured server than none
	}
	known := make([]string, 0, len(backends))
	for _, backend := range backends {
		known = append(known, backend.ID)
	}
	if err := s.db.Unscoped().Where("backend NOT IN ?", known).Delete(&models.TemplateBuild{}).Error; err != nil {
		slog.Error("template builds: cannot drop the builds of removed backends", "err", err)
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
// (backendsToBuildOn) for it when it has no build of it, or one that failed
// or was unsupported over failedBuildRetryAfter ago.
func (s *TemplateBuildService) requestMissingBuilds(backends []ttDto.BackendInfo) {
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
	asked := map[string]bool{} // templates sharing a recipe bake the same machine
	for _, template := range templates {
		if asked[template.RecipeHash] {
			continue
		}
		asked[template.RecipeHash] = true
		for _, backend := range s.backendsToBuildOn(template, backends) {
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
		err := s.tt.DeleteTemplateBuild(build.Backend, build.Hash)
		if err != nil && !errors.Is(err, ttServices.ErrTemplateBuildsUnsupported) {
			slog.Info("template builds: an unneeded build stays for now", "hash", build.Hash, "backend", build.Backend, "err", err)
			return
		}
	}
	if err := s.db.Unscoped().Delete(&build).Error; err != nil {
		slog.Error("template builds: cannot delete a build record", "hash", build.Hash, "backend", build.Backend, "err", err)
	}
}
