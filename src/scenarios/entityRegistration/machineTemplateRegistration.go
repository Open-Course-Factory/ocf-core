package scenarioRegistration

import (
	"errors"
	"net/http"

	"soli/formations/src/auth/access"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// RegisterMachineTemplate lets members read the machine templates the read
// scope gives them and edit or delete those the template hooks let them
// author. Members create templates through POST
// /organizations/:id/machine-templates, which names the organization; the
// generic POST is for administrators.
func RegisterMachineTemplate(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.MachineTemplate, dto.CreateMachineTemplateInput, dto.EditMachineTemplateInput, dto.MachineTemplateOutput](
		service,
		"MachineTemplate",
		entityManagementInterfaces.TypedEntityRegistration[models.MachineTemplate, dto.CreateMachineTemplateInput, dto.EditMachineTemplateInput, dto.MachineTemplateOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.MachineTemplate, dto.CreateMachineTemplateInput, dto.EditMachineTemplateInput, dto.MachineTemplateOutput]{
				ModelToDto: func(model *models.MachineTemplate) (dto.MachineTemplateOutput, error) {
					return MachineTemplateToOutput(model), nil
				},
				DtoToModel: MachineTemplateFromCreateInput,
				DtoToMap:   MachineTemplateUpdates,
			},
			DefaultIncludes: []string{"CompatibleInstanceTypes", "Category"},
			Computed:        machineTemplateComputed,
			Filters: map[string]entityManagementInterfaces.Filter{
				"unused":  {Doc: "true keeps the templates no live lab runs on (an archived lab still uses its template): the managers' view", Scope: unusedTemplates},
				"for_lab": {Doc: "A lab's id: keeps the templates that lab may run on, its organization's library, public templates and the lab's own: the editor's view. An unknown lab keeps none", Scope: templatesForLab},
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
					string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "machine-templates",
				EntityName: "MachineTemplate",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List machine templates", Description: "The templates of the organizations where the caller authors labs, and public ones; a reader who authors no labs gets public ones without setup_script and builds.", Tags: []string{"machine-templates"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a machine template", Description: "One template the caller may read, without setup_script and builds for a reader who authors no labs in its organization (any organization, for a public one)", Tags: []string{"machine-templates"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a machine template", Description: "Administrators only; teachers use POST /organizations/{id}/machine-templates", Tags: []string{"machine-templates"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Edit a machine template", Description: "Teacher+ of the template's organization whose plan allows templates; a public template, administrators only. A template labs run on needs mode freeze or all in the body (409 with error.details {labs, other_count} otherwise), unless the edit changes nothing. Mode all, which changes the machine under every one of those labs, takes a manager or owner of the organization, or an administrator, except on a lab's own template (lab_owned), which runs under that lab only (403 otherwise; can_apply_to_all on the template says it). A frozen template is never edited: copy it with POST /organizations/{id}/machine-templates and copy_of. compatible_instance_types, when sent, replaces the images.", Tags: []string{"machine-templates"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a machine template", Description: "Teacher+ of the template's organization whose plan allows templates; a public template, administrators only. Refused while a lab runs on it", Tags: []string{"machine-templates"}, Security: true},
			},
		},
	)
	service.RegisterReadScope("MachineTemplate", machineTemplateReadScope)
}

// machineTemplateReadScope holds both the list and GET /:id to the templates
// the caller may read (scenarioHooks.ReadableMachineTemplateIDs).
func machineTemplateReadScope(c *gin.Context, db *gorm.DB) ([]string, error) {
	if access.IsAdmin(readRoles(c)) {
		return nil, nil
	}
	return scenarioHooks.ReadableMachineTemplateIDs(db, c.GetString("userId"))
}

// unusedTemplates keeps, for ?unused=true, the templates no live lab runs on
// (models.TemplatesInUse). Any other value keeps every template.
func unusedTemplates(q *gorm.DB, value string, _ *gin.Context) *gorm.DB {
	if value != "true" {
		return q
	}
	return q.Where("machine_templates.id NOT IN (?)", models.TemplatesInUse(q.Session(&gorm.Session{NewDB: true})))
}

// templatesForLab keeps, for ?for_lab=<lab id>, the templates that lab may run
// on (models.TemplatesALabMayRunOn); none for an unknown lab.
func templatesForLab(q *gorm.DB, labID string, _ *gin.Context) *gorm.DB {
	newQuery := q.Session(&gorm.Session{NewDB: true})
	lab, err := labToListTemplatesFor(newQuery, labID)
	if err != nil || lab == nil {
		return q.Where("1 = 0")
	}
	return q.Where("machine_templates.id IN (?)", models.TemplatesALabMayRunOn(newQuery, lab).Select("machine_templates.id"))
}

// labToListTemplatesFor is the live lab ?for_lab names, nil when none is.
func labToListTemplatesFor(db *gorm.DB, labID string) (*models.Scenario, error) {
	id, err := uuid.Parse(labID)
	if err != nil {
		return nil, nil
	}
	var lab models.Scenario
	err = db.Select("id", "organization_id").First(&lab, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &lab, err
}

// MachineTemplateToOutput is the one MachineTemplate -> output mapper.
func MachineTemplateToOutput(model *models.MachineTemplate) dto.MachineTemplateOutput {
	return dto.MachineTemplateOutput{
		ID:                      model.ID,
		Name:                    model.Name,
		Title:                   model.Title,
		Description:             model.Description,
		Category:                categoryRef(model.Category),
		OrganizationID:          model.OrganizationID,
		CreatedByID:             model.CreatedByID,
		IsPublic:                model.IsPublic,
		Kind:                    model.Kind,
		Ports:                   orEmpty(model.Ports),
		InstanceKind:            model.InstanceKind,
		BrowserReady:            model.BrowserReady,
		BrowserRefusal:          model.BrowserRefusal(),
		Prebuild:                model.Prebuild,
		Disks:                   orEmpty(model.Disks),
		FrozenAt:                model.FrozenAt,
		LabOwned:                model.LabOwned,
		InstanceType:            model.InstanceType,
		OsType:                  model.OsType,
		Hostname:                model.Hostname,
		ShellPrompt:             model.ShellPrompt,
		SessionUser:             model.SessionUser,
		RequiredFeatures:        model.RequiredFeatures,
		BuildFeatures:           model.BuildFeatures,
		SetupScript:             model.SetupScript,
		MachineApps:             model.MachineApps,
		MachineDisplay:          model.MachineDisplay,
		MachineBoot:             model.MachineBoot,
		CompatibleInstanceTypes: orEmpty(InstanceTypesToOutput(model.CompatibleInstanceTypes)),
		Builds:                  []dto.TemplateBuildOutput{}, // filled on reads (MachineTemplateComputed)
		RecipeHash:              model.RecipeHash,
		CreatedAt:               model.CreatedAt,
		UpdatedAt:               model.UpdatedAt,
	}
}

// categoryRef is the template's category as outputs name it, nil without
// one (or once deleted).
func categoryRef(category *models.MachineTemplateCategory) *dto.MachineTemplateCategoryRef {
	if category == nil {
		return nil
	}
	return &dto.MachineTemplateCategoryRef{ID: category.ID, Name: category.Name, NameEn: category.NameEn}
}

// orEmpty answers none as an empty list: a client reads [] where a legacy row
// or an unset field holds null.
func orEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

// MachineTemplateFromCreateInput is the one create input -> MachineTemplate
// mapping, shared by the generic POST and the organization route. An unnamed
// kind is a server and an unnamed instance kind a container: the defaults,
// not a guess from the rest.
func MachineTemplateFromCreateInput(input dto.CreateMachineTemplateInput) *models.MachineTemplate {
	template := &models.MachineTemplate{
		Name:                    input.Name,
		Title:                   input.Title,
		Description:             input.Description,
		CategoryID:              input.CategoryID,
		OrganizationID:          input.OrganizationID,
		IsPublic:                input.IsPublic,
		Kind:                    input.Kind,
		Ports:                   input.Ports,
		InstanceKind:            input.InstanceKind,
		BrowserReady:            input.BrowserReady,
		Prebuild:                input.Prebuild,
		Disks:                   input.Disks,
		InstanceType:            input.InstanceType,
		OsType:                  input.OsType,
		Hostname:                input.Hostname,
		ShellPrompt:             input.ShellPrompt,
		SessionUser:             input.SessionUser,
		RequiredFeatures:        input.RequiredFeatures,
		BuildFeatures:           input.BuildFeatures,
		SetupScript:             input.SetupScript,
		MachineApps:             input.MachineApps,
		MachineDisplay:          input.MachineDisplay,
		MachineBoot:             input.MachineBoot,
		CompatibleInstanceTypes: TemplateImagesFromInput(input.CompatibleInstanceTypes),
	}
	template.DefaultKinds()
	return template
}

// TemplateImagesFromInput are the template's own distributions, cleaned like
// a lab's (PreferenceOrderedImages). No lab added them, so they name none.
func TemplateImagesFromInput(images []dto.MachineImageInput) []models.ScenarioInstanceType {
	out := make([]models.ScenarioInstanceType, 0, len(images))
	for _, image := range images {
		out = append(out, models.ScenarioInstanceType{InstanceType: image.InstanceType, OsType: image.OsType, Priority: image.Priority})
	}
	return models.PreferenceOrderedImages(out)
}

// MachineTemplateUpdates is the column update of an edit: only the fields it
// names, plus its mode and new images, which the template hooks take out.
func MachineTemplateUpdates(input dto.EditMachineTemplateInput) map[string]any {
	updates := map[string]any{}
	setUpdate(updates, "name", input.Name)
	setUpdate(updates, "title", input.Title)
	setUpdate(updates, "description", input.Description)
	updates["category_id"] = categoryIDEdit(input.CategoryID)
	setUpdate(updates, "is_public", input.IsPublic)
	setUpdate(updates, "kind", input.Kind)
	setUpdate(updates, "ports", input.Ports)
	setUpdate(updates, "instance_kind", input.InstanceKind)
	setUpdate(updates, "browser_ready", input.BrowserReady)
	setUpdate(updates, "prebuild", input.Prebuild)
	setUpdate(updates, "disks", input.Disks)
	setUpdate(updates, "instance_type", input.InstanceType)
	setUpdate(updates, "os_type", input.OsType)
	setUpdate(updates, "hostname", input.Hostname)
	setUpdate(updates, "shell_prompt", input.ShellPrompt)
	setUpdate(updates, "session_user", input.SessionUser)
	setUpdate(updates, "required_features", input.RequiredFeatures)
	setUpdate(updates, "build_features", input.BuildFeatures)
	setUpdate(updates, "setup_script", input.SetupScript)
	setUpdate(updates, "machine_apps", input.MachineApps)
	setUpdate(updates, "machine_display", input.MachineDisplay)
	setUpdate(updates, "machine_boot", input.MachineBoot)
	setUpdate(updates, models.MachineTemplateImagesKey, input.CompatibleInstanceTypes)
	setUpdate(updates, models.MachineTemplateEditModeKey, input.Mode)
	return updates
}

// categoryIDEdit is the category an edit sends: nil, written as NULL, for
// none. It is set whether or not the edit names it: a JSON null decodes to
// nil like a missing field, and the generic PATCH keeps only the fields the
// request named (RetainRequestedFields), so null takes the category off; ""
// does too, through the category hook.
func categoryIDEdit(categoryID *string) any {
	if categoryID == nil {
		return nil
	}
	return *categoryID
}

func setUpdate[T any](updates map[string]any, column string, value *T) {
	if value != nil {
		updates[column] = *value
	}
}
