package scenarioController

import (
	stderrors "errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"soli/formations/src/auth/errors"
	"soli/formations/src/payment/catalog"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	paymentServices "soli/formations/src/payment/services"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalDto "soli/formations/src/terminalTrainer/dto"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// MachineTemplateStartOptions godoc
// @Summary What each startable machine template would start as
// @Description Every template the caller may start a session of in the organization (organization_id, as for start-session), with the size a start resolves and whether a start would be allowed: reason is a resolution refusal (no_distribution, offline, server_not_allowed, declared_image_unavailable, as on lab cards), a composition refusal from the session options (min_size, or a feature's own reason: not_supported, plan_disabled, size_too_small), or the budget (size_over_plan, budget_exhausted). The host's free RAM is the start's to judge. Each backend's catalog is read once for the whole list.
// @Tags machine-templates
// @Produce json
// @Param organization_id query string false "Organization the sessions would start in"
// @Success 200 {array} dto.MachineTemplateStartOption
// @Failure 503 {object} errors.APIError
// @Security Bearer
// @Router /machine-templates/start-options [get]
func (sc *scenarioLaunchController) MachineTemplateStartOptions(ctx *gin.Context) {
	userID, orgID := ctx.GetString("userId"), paymentMiddleware.OrgContextID(ctx)
	plan, _ := ctx.MustGet("subscription_plan").(*paymentModels.SubscriptionPlan)
	var templates []models.MachineTemplate
	err := scenarioHooks.StartableMachineTemplates(sc.db, userID, ctx.GetStringSlice("userRoles"), orgID).
		Preload("CompatibleInstanceTypes").Order("machine_templates.name").Find(&templates).Error
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the machine templates")
		return
	}
	options := make([]dto.MachineTemplateStartOption, 0, len(templates))
	if len(templates) == 0 {
		ctx.JSON(http.StatusOK, options)
		return
	}
	judge, ok := sc.templateStartJudge(ctx, userID, orgID, plan)
	if !ok {
		return
	}
	for i := range templates {
		options = append(options, judge.option(&templates[i]))
	}
	ctx.JSON(http.StatusOK, options)
}

// templateStartJudge judges every template of one start-options request as
// a start would, on catalogs and a budget read once. On failure it has
// answered the request, and reports false.
func (sc *scenarioLaunchController) templateStartJudge(ctx *gin.Context, userID string, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan) (*startJudge, bool) {
	catalogs, err := sc.provisioningService.Catalogs(orgID, plan, "")
	if err != nil {
		respondProvisioningFailure(ctx, "machine template start options", err)
		return nil, false
	}
	features, err := sc.terminalService.GetCatalogFeatures()
	if err != nil || catalogs.Sizes == nil {
		slog.Error("cannot read the terminal catalog for the start options", "err", err)
		errors.Respond(ctx, http.StatusServiceUnavailable, "Terminal service unavailable")
		return nil, false
	}
	judge := &startJudge{catalogs: catalogs, features: features, plan: plan, orgID: orgID,
		quota: sc.quotaService(), options: map[string]*terminalDto.SessionOptionsResponse{}}
	judge.readBudget(sc.terminalService, userID)
	return judge, true
}

// startJudge says what a start of each template would be.
type startJudge struct {
	catalogs  *services.ProvisioningCatalogs
	features  []terminalDto.TTFeature
	plan      *paymentModels.SubscriptionPlan
	orgID     *uuid.UUID
	quota     paymentServices.QuotaService
	options   map[string]*terminalDto.SessionOptionsResponse // by backend and distribution
	remaining map[string]int                                 // per size key; nil when no budget could be computed
}

// readBudget reads how many more sessions of each size the caller's budget
// holds, as session-options says it (EnrichSessionOptionsBudget), once.
func (j *startJudge) readBudget(terminalService terminalServices.TerminalTrainerService, userID string) {
	every := &terminalDto.SessionOptionsResponse{}
	for _, size := range j.catalogs.Sizes {
		every.AllowedSizes = append(every.AllowedSizes, terminalDto.SessionOptionSize{TTSize: size, Allowed: true})
	}
	terminalService.EnrichSessionOptionsBudget(every, j.plan, userID)
	if every.Quota == nil || every.Quota.Scope == terminalDto.ScopeUnknown {
		return
	}
	j.remaining = map[string]int{}
	for _, size := range every.AllowedSizes {
		j.remaining[catalog.NormalizeSizeKey(size.Key)] = size.RemainingCount
	}
}

// option is what a start of template would be: the run a start resolves,
// then the start's own composition check, then the budget.
func (j *startJudge) option(template *models.MachineTemplate) dto.MachineTemplateStartOption {
	option := dto.MachineTemplateStartOption{TemplateID: template.ID, Features: []dto.MachineTemplateStartFeature{}}
	provisioning, err := j.catalogs.Resolve(templateRun(template, template.Title, j.orgID))
	if err != nil {
		option.Reason = blockReasonFor(err)
		return option
	}
	option.SizeKey = provisioning.Size
	option.Size = j.size(provisioning.Size)
	sessionOptions, err := j.sessionOptions(provisioning)
	if err != nil {
		option.Reason = blockReasonFor(err)
		return option
	}
	if !j.plan.GivesServerMachineFor(provisioning.Distribution) {
		sessionOptions = terminalServices.NeedingPaidPlan(sessionOptions)
	}
	option.Features = startFeatures(sessionOptions, provisioning.Features)
	option.Reason = j.refusal(sessionOptions, provisioning, template.Name)
	option.Allowed = option.Reason == ""
	return option
}

// refusal is why a start of the provisioning would be refused, "" for none.
func (j *startJudge) refusal(sessionOptions *terminalDto.SessionOptionsResponse, provisioning services.ScenarioProvisioning, templateName string) string {
	var refused *terminalServices.CompositionRefusal
	if stderrors.As(terminalServices.CheckCompositionAllowed(sessionOptions, provisioning.Size, provisioning.Features), &refused) {
		return refused.Reason
	}
	if j.remaining != nil && j.remaining[catalog.NormalizeSizeKey(provisioning.Size)] <= 0 {
		return j.budgetMissReason(provisioning.Size, templateName)
	}
	return ""
}

// budgetMissReason names why a size the budget has no room left for is
// refused: larger than the plan itself (no stop frees room for it), or a
// budget the caller's sessions use up.
func (j *startJudge) budgetMissReason(sizeKey, templateName string) string {
	allowed, err := j.quota.PlanAllowsSize(j.plan, sizeKey)
	if err != nil {
		slog.Warn("plan capacity check failed for a machine template", "template", templateName, "err", err)
		return blockReasonBudgetExhausted
	}
	if !allowed {
		return blockReasonSizeOverPlan
	}
	return blockReasonBudgetExhausted
}

// sessionOptions are the session options of the provisioning's distribution
// on its backend, computed once per pair.
func (j *startJudge) sessionOptions(provisioning services.ScenarioProvisioning) (*terminalDto.SessionOptionsResponse, error) {
	key := provisioning.Backend + "|" + provisioning.Distribution
	if computed, known := j.options[key]; known {
		return computed, nil
	}
	distributions, err := j.catalogs.Distributions(provisioning.Backend)
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(distributions, func(d terminalDto.TTDistribution) bool { return d.Name == provisioning.Distribution })
	if index < 0 {
		return nil, services.ErrBackendCatalogUnavailable
	}
	j.options[key] = terminalServices.ComputeSessionOptions(distributions[index], j.catalogs.Sizes, j.features, j.plan)
	return j.options[key], nil
}

// size is the catalog's description of the size key.
func (j *startJudge) size(key string) dto.MachineTemplateStartSize {
	for _, size := range j.catalogs.Sizes {
		if strings.EqualFold(size.Key, key) {
			return dto.MachineTemplateStartSize{Name: size.Name, CPUMcpu: catalog.MCPUFor(size.Key), Memory: size.Memory}
		}
	}
	return dto.MachineTemplateStartSize{}
}

// startFeatures are the features the start asks for, each as the session
// options judge it.
func startFeatures(sessionOptions *terminalDto.SessionOptionsResponse, requested map[string]bool) []dto.MachineTemplateStartFeature {
	features := []dto.MachineTemplateStartFeature{}
	for _, option := range sessionOptions.AllowedFeatures {
		if requested[option.Key] {
			features = append(features, dto.MachineTemplateStartFeature{Key: option.Key, Allowed: option.Allowed, Reason: option.Reason})
		}
	}
	return features
}
