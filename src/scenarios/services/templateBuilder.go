package services

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"gorm.io/gorm"

	"soli/formations/src/payment/catalog"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/models"
	ttDto "soli/formations/src/terminalTrainer/dto"
	terminalModels "soli/formations/src/terminalTrainer/models"
	ttServices "soli/formations/src/terminalTrainer/services"
)

// TemplateBuilder builds machine templates for one runtime, on its backends.
// TemplateBuildService decides when to ask and keeps the answers.
type TemplateBuilder interface {
	// Backends are the backends the runtime builds on, none when it builds
	// nowhere. An error says nothing of them: their builds are kept.
	Backends() ([]ttDto.BackendInfo, error)
	// BackendsOf are those of backends that build template.
	BackendsOf(template models.MachineTemplate, backends []ttDto.BackendInfo) []string
	// RequestBuild asks backend to build template's recipe. The template's
	// images must be loaded.
	RequestBuild(template models.MachineTemplate, backend string) (ttServices.TemplateBuildStatus, error)
	// ReadBuild reads backend's build of hash.
	ReadBuild(backend, hash string) (ttServices.TemplateBuildStatus, error)
	// DeleteBuild deletes backend's build of hash; one that is gone already is deleted.
	DeleteBuild(backend, hash string) error
}

func newTemplateBuilders(db *gorm.DB) terminalModels.ByRuntime[TemplateBuilder] {
	return terminalModels.ByRuntime[TemplateBuilder]{
		Server:  serverTemplateBuilder{db: db, tt: ttServices.NewTerminalTrainerService(db)},
		Browser: newBrowserTemplateBuilder(),
	}
}

// connectedBackends are the ids of the backends that are connected.
func connectedBackends(backends []ttDto.BackendInfo) []string {
	var ids []string
	for _, backend := range backends {
		if backend.Connected {
			ids = append(ids, backend.ID)
		}
	}
	return ids
}

// serverTemplateBuilder builds on tt-backend's servers.
type serverTemplateBuilder struct {
	db *gorm.DB
	tt ttServices.TerminalTrainerService
}

func (b serverTemplateBuilder) Backends() ([]ttDto.BackendInfo, error) { return b.tt.GetBackends() }

func (b serverTemplateBuilder) ReadBuild(backend, hash string) (ttServices.TemplateBuildStatus, error) {
	return b.tt.GetTemplateBuild(backend, hash)
}

func (b serverTemplateBuilder) DeleteBuild(backend, hash string) error {
	return b.tt.DeleteTemplateBuild(backend, hash)
}

// BackendsOf are the connected backends a run of template may start
// on: those its organization's policy allows, read with its author's plan
// as a session's is (BackendPolicyFor). A public template's runs come from
// every organization, so every connected backend builds it.
func (b serverTemplateBuilder) BackendsOf(template models.MachineTemplate, backends []ttDto.BackendInfo) []string {
	connected := connectedBackends(backends)
	if template.IsPublic {
		return connected
	}
	plan, _ := b.authorsPlan(template) // none: the system default's policy
	policy, err := b.tt.BackendPolicyFor(template.OrganizationID, plan)
	if err != nil {
		slog.Warn("template builds: cannot read the backend policy", "template_id", template.ID, "err", err)
		return nil
	}
	return slices.DeleteFunc(connected, func(id string) bool { return !slices.Contains(policy.Allowed, id) })
}

func (b serverTemplateBuilder) RequestBuild(template models.MachineTemplate, backend string) (ttServices.TemplateBuildStatus, error) {
	request, err := b.buildRequest(template, backend)
	if err != nil {
		return ttServices.TemplateBuildStatus{}, err
	}
	return b.tt.RequestTemplateBuild(backend, request)
}

// buildRequest is template's recipe on backend: the distribution, size and
// features a run of it would get there (resolveDistribution), with its build
// features too, since the build is when they are needed.
func (b serverTemplateBuilder) buildRequest(template models.MachineTemplate, backend string) (ttServices.TemplateBuildRequest, error) {
	distributions, err := b.tt.GetDistributions(backend)
	if err != nil {
		slog.Warn("template builds: cannot read the backend's distributions", "backend", backend, "err", err)
		return ttServices.TemplateBuildRequest{}, ttServices.ErrTerminalServerUnreachable
	}
	sizes, _ := b.tt.GetCatalogSizes() // none: resolveDistribution passes the size through
	distribution, size, features, err := resolveDistribution(models.Scenario{Machines: models.MainMachineOn(&template)}, distributions, sizes)
	if err != nil {
		return ttServices.TemplateBuildRequest{}, err
	}
	// Build features are left out of the plan check, as a session's are.
	if err := b.checkAuthorsPlanAllows(template, distribution, backend, size, features); err != nil {
		return ttServices.TemplateBuildRequest{}, err
	}
	return templateBuildRequest(template, distribution, size, features), nil
}

// errAuthorsPlanRefuses is a build its author's own session would be refused.
var errAuthorsPlanRefuses = errors.New("the template author's plan does not allow this machine")

// checkAuthorsPlanAllows refuses a build its author could not run as a
// session in the template's organization: a build is a session on the
// author's behalf, so the session path's plan checks hold for it too. A
// public template is the platform's, authored by administrators: no plan
// bounds it.
func (b serverTemplateBuilder) checkAuthorsPlanAllows(template models.MachineTemplate, distribution, backend, size string, features map[string]bool) error {
	if template.IsPublic {
		return nil
	}
	plan, err := b.authorsPlan(template)
	if err != nil {
		return err
	}
	options, err := b.tt.GetSessionOptions(plan, distribution, backend)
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
func (b serverTemplateBuilder) authorsPlan(template models.MachineTemplate) (*paymentModels.SubscriptionPlan, error) {
	if template.CreatedByID == "" {
		return nil, fmt.Errorf("%w: it has no author left to build it for", errAuthorsPlanRefuses)
	}
	result, err := paymentServices.NewEffectivePlanService(b.db).GetUserEffectivePlan(template.CreatedByID, template.OrganizationID)
	if err != nil || result.Plan == nil {
		return nil, fmt.Errorf("%w: no plan found", errAuthorsPlanRefuses)
	}
	return result.Plan, nil
}

// templateBuildRequest is template's recipe, built on distribution in size with
// features and the template's build features: the script and its environment
// are a run's.
func templateBuildRequest(template models.MachineTemplate, distribution, size string, features map[string]bool) ttServices.TemplateBuildRequest {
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
	}
}
