package scenarioRegistration

import (
	"fmt"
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
			DefaultIncludes: []string{"CompatibleInstanceTypes"},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
					string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "machine-templates",
				EntityName: "MachineTemplate",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List machine templates", Description: "The templates of the organizations where the caller authors labs, and public ones", Tags: []string{"machine-templates"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a machine template", Description: "One template the caller may read", Tags: []string{"machine-templates"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a machine template", Description: "Administrators only; teachers use POST /organizations/{id}/machine-templates", Tags: []string{"machine-templates"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Edit a machine template", Description: "Teacher+ of the template's organization whose plan allows templates; a public template, administrators only. A template labs run on needs mode freeze or all in the body (409 with error.details {labs, other_count} otherwise), unless the edit changes nothing. A frozen template is never edited: copy it with POST /organizations/{id}/machine-templates and copy_of. compatible_instance_types, when sent, replaces the images.", Tags: []string{"machine-templates"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a machine template", Description: "Teacher+ of the template's organization whose plan allows templates; a public template, administrators only. Refused while a lab runs on it", Tags: []string{"machine-templates"}, Security: true},
			},
		},
	)
	service.RegisterReadScope("MachineTemplate", machineTemplateReadScope)
	service.RegisterDtoRedactor("MachineTemplate", settleMachineTemplateReadFields)
}

// settleMachineTemplateReadFields sets what depends on the caller and the
// database on each template read: can_manage (scenarioHooks.
// CanManageMachineTemplate, which depends on the organization and the
// publication only, so a list asks once for each pair, memo kept on the
// request) and its builds.
func settleMachineTemplateReadFields(c *gin.Context, dtoPtr any, db *gorm.DB) error {
	wrapper, ok := dtoPtr.(*any)
	if !ok {
		return nil
	}
	output, ok := (*wrapper).(dto.MachineTemplateOutput)
	if !ok {
		return nil
	}
	output.CanManage = canManageTemplatesLike(c, db, models.MachineTemplate{OrganizationID: output.OrganizationID, IsPublic: output.IsPublic})
	if output.Prebuild {
		builds, err := templateBuildsOutput(db, output.ID)
		if err != nil {
			return err
		}
		output.Builds = builds
	}
	*wrapper = output
	return nil
}

// templateBuildsOutput are the builds of the template's recipe, by backend.
// ponytail: one query per template read; a join in the list if lists grow.
func templateBuildsOutput(db *gorm.DB, templateID uuid.UUID) ([]dto.TemplateBuildOutput, error) {
	var hash string
	if err := db.Model(&models.MachineTemplate{}).Where("id = ?", templateID).Pluck("recipe_hash", &hash).Error; err != nil {
		return nil, err
	}
	builds, err := models.TemplateBuildsOf(db, hash)
	out := make([]dto.TemplateBuildOutput, 0, len(builds))
	for _, build := range builds {
		out = append(out, dto.TemplateBuildOutput{Backend: build.Backend, Status: build.Status, Message: build.Message})
	}
	return out, err
}

const canManageMemoKey = "machine_template_can_manage"

func canManageTemplatesLike(c *gin.Context, db *gorm.DB, template models.MachineTemplate) bool {
	memo, _ := c.Get(canManageMemoKey)
	answers, ok := memo.(map[string]bool)
	if !ok {
		answers = map[string]bool{}
		c.Set(canManageMemoKey, answers)
	}
	org := "platform"
	if template.OrganizationID != nil {
		org = template.OrganizationID.String()
	}
	key := fmt.Sprintf("%s|%t", org, template.IsPublic)
	if answer, known := answers[key]; known {
		return answer
	}
	answers[key] = scenarioHooks.CanManageMachineTemplate(db, c.GetString("userId"), readRoles(c), &template)
	return answers[key]
}

// machineTemplateReadScope holds both the list and GET /:id to the templates
// the caller may read (scenarioHooks.ReadableMachineTemplateIDs).
func machineTemplateReadScope(c *gin.Context, db *gorm.DB) ([]string, error) {
	if access.IsAdmin(readRoles(c)) {
		return nil, nil
	}
	return scenarioHooks.ReadableMachineTemplateIDs(db, c.GetString("userId"))
}

// MachineTemplateToOutput is the one MachineTemplate -> output mapper.
func MachineTemplateToOutput(model *models.MachineTemplate) dto.MachineTemplateOutput {
	return dto.MachineTemplateOutput{
		ID:                      model.ID,
		Name:                    model.Name,
		Title:                   model.Title,
		Description:             model.Description,
		OrganizationID:          model.OrganizationID,
		CreatedByID:             model.CreatedByID,
		IsPublic:                model.IsPublic,
		Kind:                    model.Kind,
		Ports:                   orEmpty(model.Ports),
		InstanceKind:            model.InstanceKind,
		BrowserReady:            model.BrowserReady,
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
		CompatibleInstanceTypes: InstanceTypesToOutput(model.CompatibleInstanceTypes),
		Builds:                  []dto.TemplateBuildOutput{}, // settled on reads (settleMachineTemplateReadFields)
		CreatedAt:               model.CreatedAt,
		UpdatedAt:               model.UpdatedAt,
	}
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
	if template.Kind == "" {
		template.Kind = models.MachineKindServer
	}
	if template.InstanceKind == "" {
		template.InstanceKind = models.InstanceKindContainer
	}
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

func setUpdate[T any](updates map[string]any, column string, value *T) {
	if value != nil {
		updates[column] = *value
	}
}
