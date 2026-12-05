package scenarioRegistration

import (
	"net/http"

	"soli/formations/src/auth/access"
	scenarioHooks "soli/formations/src/scenarios/hooks"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

// RegisterMachineTemplate lets members read the machine templates the read
// scope gives them, and nobody write them yet: a lab's machine is still
// edited through the lab. No write route, so no create or edit converter.
func RegisterMachineTemplate(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.MachineTemplate, dto.MachineTemplateNoWrite, dto.MachineTemplateNoWrite, dto.MachineTemplateOutput](
		service,
		"MachineTemplate",
		entityManagementInterfaces.TypedEntityRegistration[models.MachineTemplate, dto.MachineTemplateNoWrite, dto.MachineTemplateNoWrite, dto.MachineTemplateOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.MachineTemplate, dto.MachineTemplateNoWrite, dto.MachineTemplateNoWrite, dto.MachineTemplateOutput]{
				ModelToDto: func(model *models.MachineTemplate) (dto.MachineTemplateOutput, error) {
					return dto.MachineTemplateOutput{
						ID:                      model.ID,
						Name:                    model.Name,
						Title:                   model.Title,
						Description:             model.Description,
						OrganizationID:          model.OrganizationID,
						CreatedByID:             model.CreatedByID,
						IsPublic:                model.IsPublic,
						Kind:                    model.Kind,
						Ports:                   model.Ports,
						InstanceKind:            model.InstanceKind,
						BrowserReady:            model.BrowserReady,
						Disks:                   model.Disks,
						FrozenAt:                model.FrozenAt,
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
						CreatedAt:               model.CreatedAt,
						UpdatedAt:               model.UpdatedAt,
					}, nil
				},
			},
			DefaultIncludes: []string{"CompatibleInstanceTypes"},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + ")",
					string(authModels.Admin):  "(" + http.MethodGet + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "machine-templates",
				EntityName: "MachineTemplate",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List machine templates", Description: "Retrieve every machine template (administrators only)", Tags: []string{"machine-templates"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a machine template", Description: "Retrieve one machine template by ID (administrators only)", Tags: []string{"machine-templates"}, Security: true},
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
