package scenarioController

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"soli/formations/src/auth/errors"
	"soli/formations/src/entityManagement/hooks"
	entityManagementController "soli/formations/src/entityManagement/routes"
	"soli/formations/src/scenarios/dto"
	scenarioRegistration "soli/formations/src/scenarios/entityRegistration"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"gorm.io/gorm"
)

type machineTemplateController struct {
	db      *gorm.DB
	generic entityManagementController.GenericController
}

func NewMachineTemplateController(db *gorm.DB) *machineTemplateController {
	return &machineTemplateController{db: db, generic: entityManagementController.NewGenericController(db, nil)}
}

// Edit godoc
// @Summary Edit a machine template
// @Description Teacher+ of the template's organization whose plan allows templates (CanAuthorMachineTemplates). The body holds the fields to change and, for a template labs run on, a mode: "all" edits it under every lab; "freeze" keeps the current version, frozen, for those labs and edits the template for the labs to come; "copy" leaves template and labs alone and saves the edit as a new template of the same organization, answered with 201. A template no lab uses needs no mode. Without one on a template in use: 409 with error.details {labs:[{id,name,title}], other_count}. A frozen template refuses edits (409) but accepts copy. compatible_instance_types, when sent, replaces the images.
// @Tags machine-templates
// @Accept json
// @Produce json
// @Param id path string true "Machine template ID"
// @Param body body dto.EditMachineTemplateInput true "Fields to change, and the mode"
// @Success 201 {object} dto.MachineTemplateOutput "mode copy: the new template"
// @Success 204 "saved"
// @Failure 400 {object} errors.APIError
// @Failure 403 {object} errors.APIError
// @Failure 404 {object} errors.APIError
// @Failure 409 {object} errors.APIError
// @Security Bearer
// @Router /machine-templates/{id} [patch]
func (c *machineTemplateController) Edit(ctx *gin.Context) {
	body, err := io.ReadAll(ctx.Request.Body)
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid request body")
		return
	}
	var input dto.EditMachineTemplateInput
	if json.Unmarshal(body, &input) == nil && input.Mode != nil && *input.Mode == models.MachineTemplateEditModeCopy {
		c.saveEditAsCopy(ctx, input)
		return
	}
	ctx.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.generic.EditEntity(ctx)
}

// saveEditAsCopy creates a new template of the source's organization: the
// source's machine and images with the edit applied, authored by the caller.
// The source and its labs are untouched, so a frozen source copies too.
func (c *machineTemplateController) saveEditAsCopy(ctx *gin.Context, edit dto.EditMachineTemplateInput) {
	sourceID, err := uuid.Parse(ctx.Param("id"))
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, "Invalid machine template ID")
		return
	}
	if !c.requireReadable(ctx, sourceID) {
		return
	}
	var source models.MachineTemplate
	if err := c.db.Preload("CompatibleInstanceTypes").First(&source, "id = ?", sourceID).Error; err != nil {
		errors.Respond(ctx, http.StatusNotFound, "Machine template not found")
		return
	}
	copied, err := editedCopyOf(source, edit)
	if err != nil {
		errors.Respond(ctx, http.StatusBadRequest, err.Error())
		return
	}
	c.createTemplate(ctx, copied)
}

// editedCopyOf is source's machine, identity and images, with edit applied.
func editedCopyOf(source models.MachineTemplate, edit dto.EditMachineTemplateInput) (*models.MachineTemplate, error) {
	copied := source.MachineCopy()
	copied.Name, copied.Title, copied.Description = source.Name, source.Title, source.Description
	copied.OrganizationID = source.OrganizationID
	copied.CompatibleInstanceTypes = models.CopiesOfImages(source.CompatibleInstanceTypes)
	if edit.CompatibleInstanceTypes != nil {
		copied.CompatibleInstanceTypes = scenarioRegistration.TemplateImagesFromInput(*edit.CompatibleInstanceTypes)
	}
	updates := scenarioRegistration.MachineTemplateUpdates(edit)
	delete(updates, models.MachineTemplateEditModeKey)
	delete(updates, models.MachineTemplateImagesKey)
	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{TagName: "json", Result: copied})
	if err != nil {
		return nil, err
	}
	return copied, decoder.Decode(updates)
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
// author), saves the template and answers 201 with it.
func (c *machineTemplateController) createTemplate(ctx *gin.Context, template *models.MachineTemplate) {
	if err := runMachineTemplateBeforeCreateHooks(ctx, template); err != nil {
		entityManagementController.HandleEntityError(ctx, err)
		return
	}
	if err := c.db.Create(template).Error; err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to create the machine template")
		return
	}
	output := scenarioRegistration.MachineTemplateToOutput(template)
	output.CanManage = true // the hooks just checked the caller authors it
	ctx.JSON(http.StatusCreated, output)
}

// takeImagesOf gives template copies of the images of the template sourceID,
// which the caller must be able to read. On failure it has answered the
// request, and reports false.
func (c *machineTemplateController) takeImagesOf(ctx *gin.Context, template *models.MachineTemplate, sourceID uuid.UUID) bool {
	if !c.requireReadable(ctx, sourceID) {
		return false
	}
	var images []models.ScenarioInstanceType
	if err := c.db.Where("machine_template_id = ?", sourceID).Order("priority").Find(&images).Error; err != nil {
		errors.Respond(ctx, http.StatusInternalServerError, "Failed to read the template's images")
		return false
	}
	template.CompatibleInstanceTypes = models.CopiesOfImages(images)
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

// runMachineTemplateBeforeCreateHooks runs the checks the generic POST runs,
// so a create route of its own cannot skip them.
func runMachineTemplateBeforeCreateHooks(ctx *gin.Context, template *models.MachineTemplate) error {
	return hooks.GlobalHookRegistry.ExecuteHooks(&hooks.HookContext{
		EntityName: "MachineTemplate",
		HookType:   hooks.BeforeCreate,
		NewEntity:  template,
		UserID:     ctx.GetString("userId"),
		UserRoles:  ctx.GetStringSlice("userRoles"),
		Context:    ctx.Request.Context(),
	})
}
