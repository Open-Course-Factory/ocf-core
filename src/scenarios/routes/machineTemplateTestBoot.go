package scenarioController

import (
	"net/http"

	"soli/formations/src/auth/access"
	"soli/formations/src/auth/errors"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	terminalServices "soli/formations/src/terminalTrainer/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// TestBootMachineTemplate godoc
// @Summary Test-boot a machine template
// @Description Starts a terminal of the template for the caller, on the caller's own plan and budget, through the path every lab run takes, with no steps and no setup script: the machine as it boots. The same right as editing the template (CanAuthorMachineTemplates). Optional ?backend= picks the server, as for a launch.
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
	orgID := sc.testBootOrganization(ctx, template)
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
	// No setup script runs, so nothing would ever take the build features back.
	provisioning.BuildFeatures = nil
	session, ok := sc.provisionScenarioTerminal(ctx, userID, &run, provisioning, orgID, planResult.Plan, "template-test-")
	if !ok {
		return
	}
	ctx.JSON(http.StatusCreated, dto.MachineTemplateTestBootOutput{
		TerminalSessionID: session.SessionID, ExpiresAt: session.ExpiresAt, Backend: session.Backend,
	})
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

// testBootOrganization is the organization whose plan and backends the test
// boot runs on: the template's. A platform administrator outside it has no
// plan there, and boots on their own, on a terminal of no organization, as a
// preview does.
func (sc *scenarioLaunchController) testBootOrganization(ctx *gin.Context, template *models.MachineTemplate) *uuid.UUID {
	orgID := template.OrganizationID
	if orgID != nil && access.IsAdmin(ctx.GetStringSlice("userRoles")) && !sc.isActiveOrgMember(ctx.GetString("userId"), *orgID) {
		return nil
	}
	return orgID
}
