package scenarioController

import (
	"log/slog"
	"net/http"

	"soli/formations/src/auth/errors"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"
	scenarioServices "soli/formations/src/scenarios/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type machineTemplateController struct {
	db *gorm.DB
}

func NewMachineTemplateController(db *gorm.DB) *machineTemplateController {
	return &machineTemplateController{db: db}
}

// OrgCreate godoc
// @Summary Create a machine template in an organization
// @Description Teacher+ of the organization whose plan allows machine templates, while the platform switch is on. The path names the organization; the caller becomes the author. With copy_of and no compatible_instance_types, the new template takes the images of that template, which the caller must be able to read.
// @Tags machine-templates
// @Accept json
// @Produce json
// @Param id path string true "Organization ID"
// @Param body body dto.CreateOrgMachineTemplateInput true "The new template"
// @Success 201 {object} dto.MachineTemplateOutput
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError "copy_of names no template the caller can read"
// @Security Bearer
// @Router /organizations/{id}/machine-templates [post]
func (c *machineTemplateController) OrgCreate(ctx *gin.Context) {
	orgID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	var input dto.CreateOrgMachineTemplateInput
	if err := ctx.ShouldBindJSON(&input); err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}
	template := scenarioRegistration.MachineTemplateFromCreateInput(input.CreateMachineTemplateInput)
	template.OrganizationID = &orgID
	if input.CopyOf != nil && len(template.CompatibleInstanceTypes) == 0 && !c.takeImagesOf(ctx, template, *input.CopyOf) {
		return
	}
	c.createTemplate(ctx, template)
}

// createTemplate runs the create hooks (who may author it, its shape, its
// author), saves the template, runs the after-create hooks (its audit row)
// and answers 201 with it.
func (c *machineTemplateController) createTemplate(ctx *gin.Context, template *models.MachineTemplate) {
	if err := runMachineTemplateCreateHooks(ctx, hooks.BeforeCreate, template); err != nil {
		entityManagementController.HandleEntityError(ctx, err)
		return
	}
	if err := c.db.Create(template).Error; err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to create the machine template")
		return
	}
	// An after-hook failure (asking for its builds) does not undo the save.
	if err := runMachineTemplateCreateHooks(ctx, hooks.AfterCreate, template); err != nil {
		slog.Warn("after_create hooks failed for a machine template", "template_id", template.ID, "err", err) // as the generic POST
	}
	output := scenarioRegistration.MachineTemplateToOutput(template)
	if err := scenarioRegistration.MachineTemplateComputedIn(c.db, ctx, []*dto.MachineTemplateOutput{&output}); err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the machine template back")
		return
	}
	ctx.JSON(http.StatusCreated, output)
}

// takeImagesOf gives template copies of the images of the template sourceID,
// which the caller must be able to read. On failure it has answered the
// request, and reports false.
func (c *machineTemplateController) takeImagesOf(ctx *gin.Context, template *models.MachineTemplate, sourceID uuid.UUID) bool {
	if !c.requireReadable(ctx, sourceID) {
		return false
	}
	images, err := models.ImagesForACopy(c.db, sourceID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the template's images")
		return false
	}
	template.CompatibleInstanceTypes = images
	return true
}

// Usage godoc
// @Summary Labs running on a machine template
// @Description The labs the caller can see, and how many others: what the edit warning shows. The same shape as the details of the 409 an edit without a mode gets.
// @Tags machine-templates
// @Produce json
// @Param id path string true "Machine template ID"
// @Success 200 {object} scenarioHooks.MachineTemplateUsage
// @Failure 404 {object} errors.APIError
// @Security Bearer
// @Router /machine-templates/{id}/usage [get]
func (c *machineTemplateController) Usage(ctx *gin.Context) {
	templateID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid machine template ID")
		return
	}
	if !c.requireReadable(ctx, templateID) {
		return
	}
	usage, err := scenarioHooks.MachineTemplateUsageFor(c.db, templateID, ctx.GetString("userId"), ctx.GetStringSlice("userRoles"))
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the template's labs")
		return
	}
	ctx.JSON(http.StatusOK, usage)
}

// requireReadable answers 404 for a template the caller may not read, the
// same answer as a missing one. On failure it has answered the request, and
// reports false.
func (c *machineTemplateController) requireReadable(ctx *gin.Context, templateID uuid.UUID) bool {
	readable, err := scenarioHooks.CanReadMachineTemplate(c.db, ctx.GetString("userId"), ctx.GetStringSlice("userRoles"), templateID)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the machine template")
		return false
	}
	if !readable {
		errors.Respond(ctx, http.StatusNotFound, "Machine template not found")
		return false
	}
	return true
}

// runMachineTemplateCreateHooks runs the hooks of hookType the generic POST
// runs, so a create route of its own cannot skip them. The generic create is
// administrators'; this route's own rule, that the caller authors templates
// in the organization the path names, is the authorization hook's
// (scenarioHooks.MachineTemplateAuthors), so the generated rule hook stands
// aside.
func runMachineTemplateCreateHooks(ctx *gin.Context, hookType hooks.HookType, template *models.MachineTemplate) error {
	return hooks.GlobalHookRegistry.ExecuteHooks(&hooks.HookContext{
		EntityName:          "MachineTemplate",
		HookType:            hookType,
		EntityID:            template.ID,
		NewEntity:           template,
		UserID:              ctx.GetString("userId"),
		UserRoles:           ctx.GetStringSlice("userRoles"),
		Context:             ctx.Request.Context(),
		RuleEnforcedByRoute: true,
	})
}

// Promote godoc
// @Summary Move a lab's own machine template into the library
// @Description Turns a lab's own template (lab_owned) into a library template of its organization: every teacher who authors templates there may then pick and edit it, and the labs on it keep running on it. For those who may manage it (the lab's author or a manager of the organization). A library template answers 204 unchanged; a frozen copy, kept for the labs that ran on it, 409.
// @Tags machine-templates
// @Param id path string true "Machine template ID"
// @Success 204
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 409 {object} errors.APIError
// @Security Bearer
// @Router /machine-templates/{id}/promote [post]
func (c *machineTemplateController) Promote(ctx *gin.Context) {
	template, ok := c.loadManageableTemplate(ctx)
	if !ok {
		return
	}
	if template.FrozenAt != nil {
		errors.Respond(ctx, http.StatusConflict, "A frozen machine template is kept for the labs that ran on it: copy it to put a version in the library")
		return
	}
	if err := c.db.Model(template).Update("lab_owned", false).Error; err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to move the machine template into the library")
		return
	}
	ctx.Status(http.StatusNoContent)
}

// History godoc
// @Summary A machine template's change history
// @Description The template's audit rows, newest first: who created, edited, froze or deleted it, and which labs each change reached (the labs the caller can see, and how many others), or which lab moved onto it. For those who may manage the template, as an edit is.
// @Tags machine-templates
// @Produce json
// @Param id path string true "Machine template ID"
// @Param page query int false "Page number (default 1)"
// @Param size query int false "Page size (default 20, max 100)"
// @Success 200 {object} entityManagementController.PaginationResponse
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Security Bearer
// @Router /machine-templates/{id}/history [get]
func (c *machineTemplateController) History(ctx *gin.Context) {
	template, ok := c.loadManageableTemplate(ctx)
	if !ok {
		return
	}
	page, pageSize := entityManagementController.OffsetPageParams(ctx)
	entries, total, err := scenarioHooks.MachineTemplateHistoryFor(c.db, template.ID, ctx.GetString("userId"), ctx.GetStringSlice("userRoles"), page, pageSize)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the machine template's history")
		return
	}
	data := make([]any, len(entries))
	for i := range entries {
		data[i] = entries[i]
	}
	ctx.JSON(http.StatusOK, entityManagementController.NewPaginationResponse(data, total, page, pageSize))
}

// loadManageableTemplate answers 404 for a template the caller may not read
// and 403 for one they may not manage. On failure it has answered the
// request, and reports false.
func (c *machineTemplateController) loadManageableTemplate(ctx *gin.Context) (*models.MachineTemplate, bool) {
	templateID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid machine template ID")
		return nil, false
	}
	if !c.requireReadable(ctx, templateID) {
		return nil, false
	}
	var template models.MachineTemplate
	if err := c.db.First(&template, "id = ?", templateID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Machine template not found")
		return nil, false
	}
	if !scenarioHooks.CanManageMachineTemplate(c.db, ctx.GetString("userId"), ctx.GetStringSlice("userRoles"), &template) {
		errors.Respond(ctx, http.StatusForbidden, "You may not change this machine template")
		return nil, false
	}
	return &template, true
}

// Builds godoc
// @Summary Refresh a machine template's builds
// @Description Asks each backend where its build of the template stands, keeps the answer, and returns the builds with what the setup script printed (output). Only for those who may manage the template: the output can print what the script holds.
// @Tags machine-templates
// @Produce json
// @Param id path string true "Machine template ID"
// @Success 200 {object} dto.MachineTemplateBuildsOutput
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 409 {object} errors.APIError "prebuild is off"
// @Security Bearer
// @Router /machine-templates/{id}/builds [get]
func (c *machineTemplateController) Builds(ctx *gin.Context) {
	template, ok := c.loadManageableTemplate(ctx)
	if !ok {
		return
	}
	if !template.Prebuild {
		errors.Respond(ctx, http.StatusConflict, "prebuild is off: this template has no builds to show")
		return
	}
	reports, err := scenarioServices.NewTemplateBuildService(c.db).RefreshBuilds(template.RecipeHash)
	if err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the template's builds")
		return
	}
	out := dto.MachineTemplateBuildsOutput{Builds: make([]dto.TemplateBuildOutput, 0, len(reports))}
	for _, report := range reports {
		out.Builds = append(out.Builds, dto.TemplateBuildOutput{Backend: report.Backend, Status: report.Status, Message: report.Message, Output: report.Output})
	}
	ctx.JSON(http.StatusOK, out)
}
