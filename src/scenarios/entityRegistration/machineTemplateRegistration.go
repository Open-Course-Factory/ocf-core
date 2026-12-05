package scenarioRegistration

import (
	"net/http"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

// RegisterMachineTemplate lets platform administrators read machine
// templates, and nobody write them: a lab's machine is still edited through
// the lab, where the machine hooks validate it, and a template a live lab
// runs on must not be deleted. Writes, with their checks, come with teacher
// access. No write route, so no create or edit converter.
func RegisterMachineTemplate(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.MachineTemplate, dto.MachineTemplateNoWrite, dto.MachineTemplateNoWrite, dto.MachineTemplateOutput](
		service,
		"MachineTemplate",
		entityManagementInterfaces.TypedEntityRegistration[models.MachineTemplate, dto.MachineTemplateNoWrite, dto.MachineTemplateNoWrite, dto.MachineTemplateOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.MachineTemplate, dto.MachineTemplateNoWrite, dto.MachineTemplateNoWrite, dto.MachineTemplateOutput]{
				ModelToDto: func(model *models.MachineTemplate) (dto.MachineTemplateOutput, error) {
					return dto.MachineTemplateOutput{
						ID:                      model.ID,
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
					string(authModels.Admin): "(" + http.MethodGet + ")",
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
}
