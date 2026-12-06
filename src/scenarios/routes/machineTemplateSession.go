package scenarioController

import (
	stderrors "errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"soli/formations/src/auth/errors"
	paymentMiddleware "soli/formations/src/payment/middleware"
	paymentModels "soli/formations/src/payment/models"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalDto "soli/formations/src/terminalTrainer/dto"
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
// orgID: one outside the library (a lab's own, a frozen copy), one of
// another organization, or none, and 403 while
// the platform's machine templates are switched off. On failure it has
// answered the request, and reports false.
func (sc *scenarioLaunchController) loadStartableTemplate(ctx *gin.Context, templateID uuid.UUID, orgID *uuid.UUID) (*models.MachineTemplate, bool) {
	if !terminalServices.MachineTemplatesEnabled(sc.db) {
		errors.Respond(ctx, http.StatusForbidden, "Machine templates are switched off")
		return nil, false
	}
	var template models.MachineTemplate
	err := sc.db.Preload("CompatibleInstanceTypes").First(&template, "id = ? AND "+models.InTheLibrary, templateID, false).Error
	if err != nil || !template.UsableIn(orgID) {
		errors.Respond(ctx, http.StatusNotFound, "Machine template not found")
		return nil, false
	}
	return &template, true
}

// bootedTemplateMachine is a template's machine brought up: its terminal,
// and how its setup script went (setup nil when it has none).
type bootedTemplateMachine struct {
	session  *terminalDto.TerminalSessionResponse
	setup    *services.MachineSetupResult
	setupErr error
}

// bootTemplateMachine is the one way a template's machine is brought up
// outside a lab: a terminal for userID, named terminalName, in orgID and paid
// by plan, through the path every lab run takes (plan, budget, backend),
// then its setup script run as a lab run's setup runs it, or the copy of its
// ready build. A test boot and a template session differ only in who may
// ask. On failure to start the terminal it has answered the request, and
// reports false; a setup failure leaves the terminal up and is reported in
// setupErr.
func (sc *scenarioLaunchController) bootTemplateMachine(ctx *gin.Context, userID string, template *models.MachineTemplate, terminalName string, orgID *uuid.UUID, plan *paymentModels.SubscriptionPlan, backend string) (bootedTemplateMachine, bool) {
	// A run of no lab: the template's machine under the terminal's name.
	run := models.Scenario{Name: template.Name, Title: terminalName, OrganizationID: orgID, MachineTemplate: template}
	provisioning, ok := sc.resolveProvisioning(ctx, run, models.ScenarioMachineIncus, orgID, plan, backend)
	if !ok {
		return bootedTemplateMachine{}, false
	}
	runsSetup := template.SetupScript != ""
	if !runsSetup {
		provisioning.BuildFeatures = nil // no script, so nothing would ever take them back
	}
	session, ok := sc.provisionScenarioTerminal(ctx, userID, &run, "", provisioning, orgID, plan, "")
	if !ok {
		return bootedTemplateMachine{}, false
	}
	machine := bootedTemplateMachine{session: session}
	if runsSetup {
		result, err := sc.sessionService.RunMachineSetup(session.SessionID, &run)
		machine.setup, machine.setupErr = &result, err
		if err != nil {
			slog.Error("cannot run a machine template's setup script", "terminal_session_id", session.SessionID, "err", err)
		}
	}
	return machine, true
}
