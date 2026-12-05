package scenarioController

import (
	stderrors "errors"
	"io"
	"net/http"
	"strings"

	"soli/formations/src/auth/errors"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// StartMachineTemplateSession godoc
// @Summary Start a terminal session of a machine template
// @Description Starts a terminal of a library template (not a lab's own) usable in the organization the session is started in (organization_id, as for a composed session; none: a personal session, public and platform templates only). Any member who may start a composed session there may start one: same plan chain, budget and backend checks. The machine is the template's: its distribution, size and features, its setup script run as a lab run runs it, or the copy of its ready build. Answers once the setup script is done (up to 5 minutes). The session then lives like any terminal.
// @Tags machine-templates
// @Accept json
// @Produce json
// @Param id path string true "Machine template ID"
// @Param body body dto.StartMachineTemplateSessionInput false "Terminal name and organization"
// @Success 200 {object} terminalDto.TerminalSessionResponse
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Security Bearer
// @Router /machine-templates/{id}/start-session [post]
func (sc *scenarioLaunchController) StartMachineTemplateSession(ctx *gin.Context) {
	if paymentMiddleware.GatePastDueBeyondGrace(ctx) {
		return
	}
	templateID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid machine template ID")
		return
	}
	var input dto.StartMachineTemplateSessionInput
	if err := ctx.ShouldBindJSON(&input); err != nil && !stderrors.Is(err, io.EOF) {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}
	orgID := paymentMiddleware.OrgContextID(ctx)
	template, ok := sc.loadStartableTemplate(ctx, templateID, orgID)
	if !ok {
		return
	}
	plan, _ := ctx.MustGet("subscription_plan").(*paymentModels.SubscriptionPlan)
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = template.Title
	}
	machine, ok := sc.bootTemplateMachine(ctx, ctx.GetString("userId"), template, name, orgID, plan, "")
	if !ok {
		return
	}
	ctx.JSON(http.StatusOK, machine.session)
}

// loadStartableTemplate answers 404 for a template no session may start in
// orgID: a lab's own, one of another organization, or none, and 403 while
// the platform's machine templates are switched off. On failure it has
// answered the request, and reports false.
func (sc *scenarioLaunchController) loadStartableTemplate(ctx *gin.Context, templateID uuid.UUID, orgID *uuid.UUID) (*models.MachineTemplate, bool) {
	if !terminalServices.MachineTemplatesEnabled(sc.db) {
		errors.Respond(ctx, http.StatusForbidden, "Machine templates are switched off")
		return nil, false
	}
	var template models.MachineTemplate
	err := sc.db.Preload("CompatibleInstanceTypes").First(&template, "id = ? AND lab_owned = ?", templateID, false).Error
	if err != nil || !template.UsableIn(orgID) {
		errors.Respond(ctx, http.StatusNotFound, "Machine template not found")
		return nil, false
	}
	return &template, true
}
