package scenarioController

import (
	"log/slog"
	"net/http"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/errors"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// TestBootMachineTemplate godoc
// @Summary Test-boot a machine template
// @Description Starts a terminal of the template for the caller, on the caller's own plan and budget, through the path every lab run takes, with no steps, and runs its setup script as a lab run's setup runs it. Answers once the script is done (up to 5 minutes), with setup_output (stdout then stderr) and setup_exit_code (null without a setup script, -1 when it could not be run). On a backend holding the template's ready build, the machine is that build's copy, its script already run: setup_from_build is true, setup_exit_code null, and setup_output what the script printed when the build ran it. The same right as editing the template (CanAuthorMachineTemplates). Optional ?backend= picks the server, as for a launch.
// @Tags machine-templates
// @Produce json
// @Param id path string true "Machine template ID"
// @Param backend query string false "Backend to start the terminal on"
// @Success 201 {object} dto.MachineTemplateTestBootOutput
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Security Bearer
// @Router /machine-templates/{id}/test-boot [post]
func (sc *scenarioLaunchController) TestBootMachineTemplate(ctx *gin.Context) {
	templateID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid machine template ID")
		return
	}
	template, ok := sc.loadAuthorableTemplate(ctx, templateID)
	if !ok {
		return
	}
	userID := ctx.GetString("userId")
	orgID := sc.organizationToRunIn(ctx, template.OrganizationID)
	planResult, ok := sc.resolveTerminalPlan(ctx, userID, orgID)
	if !ok {
		return
	}
	// A run of no lab: the template's machine under the template's name.
	run := models.Scenario{Name: template.Name, Title: template.Title, OrganizationID: orgID, MachineTemplate: template}
	provisioning, ok := sc.resolveProvisioning(ctx, run, models.ScenarioMachineIncus, orgID, planResult.Plan, ctx.Query("backend"))
	if !ok {
		return
	}
	runsSetup := template.SetupScript != ""
	if !runsSetup {
		provisioning.BuildFeatures = nil // no script, so nothing would ever take them back
	}
	session, ok := sc.provisionScenarioTerminal(ctx, userID, &run, "", provisioning, orgID, planResult.Plan, "template-test-")
	if !ok {
		return
	}
	out := dto.MachineTemplateTestBootOutput{TerminalSessionID: session.SessionID, ExpiresAt: session.ExpiresAt, Backend: session.Backend}
	if runsSetup {
		sc.runTestBootSetup(&out, &run)
	}
	ctx.JSON(http.StatusCreated, out)
}

// runTestBootSetup runs the setup script on the test boot's terminal and
// says what it printed and how it ended. A machine copied from the
// template's ready build ran it there: the build's output stands for it. A
// script that could not be run leaves the terminal up for the author to
// look, with exit -1 and no detail: the error may name the terminal server.
func (sc *scenarioLaunchController) runTestBootSetup(out *dto.MachineTemplateTestBootOutput, run *models.Scenario) {
	result, err := sc.sessionService.RunMachineSetup(out.TerminalSessionID, run)
	if err != nil {
		slog.Error("test boot: cannot run the setup script", "terminal_session_id", out.TerminalSessionID, "err", err)
		couldNotRun := -1
		out.SetupOutput, out.SetupExitCode = "The setup script could not be run", &couldNotRun
		return
	}
	if result.FromBuild != "" {
		out.SetupFromBuild = true
		out.SetupOutput = services.NewTemplateBuildService(sc.db).PrintedOutput(result.FromBuild, out.Backend)
		return
	}
	out.SetupOutput, out.SetupExitCode = result.Output, &result.ExitCode
}

// loadAuthorableTemplate answers 404 for a template the caller may not read
// and 403 for one they may not author. On failure it has answered the
// request, and reports false.
func (sc *scenarioLaunchController) loadAuthorableTemplate(ctx *gin.Context, templateID uuid.UUID) (*models.MachineTemplate, bool) {
	userID, roles := ctx.GetString("userId"), ctx.GetStringSlice("userRoles")
	readable, err := scenarioHooks.CanReadMachineTemplate(sc.db, userID, roles, templateID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the machine template")
		return nil, false
	}
	var template models.MachineTemplate
	if !readable || sc.db.Preload("CompatibleInstanceTypes").First(&template, "id = ?", templateID).Error != nil {
		errors.Respond(ctx, http.StatusNotFound, "Machine template not found")
		return nil, false
	}
	if !terminalServices.CanAuthorMachineTemplates(sc.db, userID, roles, template.OrganizationID) {
		errors.Respond(ctx, http.StatusForbidden, "Test-booting a machine template takes the right to author it: a teacher role and a plan that includes machine templates")
		return nil, false
	}
	return &template, true
}

// organizationToRunIn is the organization whose plan and backends a run the
// caller starts outside any assignment (a preview, a test boot) runs on:
// orgID, except for a platform administrator outside it, who has no plan
// there and runs on their own, on a terminal of no organization.
func (sc *scenarioLaunchController) organizationToRunIn(ctx *gin.Context, orgID *uuid.UUID) *uuid.UUID {
	if orgID != nil && access.IsAdmin(ctx.GetStringSlice("userRoles")) && !sc.isActiveOrgMember(ctx.GetString("userId"), *orgID) {
		return nil
	}
	return orgID
}
