package scenarioRegistration

import (
	"net/http"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

// RegisterMachineTemplate exposes machine templates to platform
// administrators only: no Member route, so no Layer 2 hook is needed until
// teachers get access.
func RegisterMachineTemplate(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.MachineTemplate, dto.CreateMachineTemplateInput, dto.EditMachineTemplateInput, dto.MachineTemplateOutput](
		service,
		"MachineTemplate",
		entityManagementInterfaces.TypedEntityRegistration[models.MachineTemplate, dto.CreateMachineTemplateInput, dto.EditMachineTemplateInput, dto.MachineTemplateOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.MachineTemplate, dto.CreateMachineTemplateInput, dto.EditMachineTemplateInput, dto.MachineTemplateOutput]{
				ModelToDto: func(model *models.MachineTemplate) (dto.MachineTemplateOutput, error) {
					return dto.MachineTemplateOutput{
						ID:                      model.ID,
						Name:                    model.Name,
						Title:                   model.Title,
						Description:             model.Description,
						CreatedByID:             model.CreatedByID,
						OrganizationID:          model.OrganizationID,
						IsPublic:                model.IsPublic,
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
						CompatibleInstanceTypes: instanceTypesToOutput(model.CompatibleInstanceTypes),
						CreatedAt:               model.CreatedAt,
						UpdatedAt:               model.UpdatedAt,
					}, nil
				},
				DtoToModel: func(input dto.CreateMachineTemplateInput) *models.MachineTemplate {
					return &models.MachineTemplate{
						Name:             input.Name,
						Title:            input.Title,
						Description:      input.Description,
						OrganizationID:   input.OrganizationID,
						IsPublic:         input.IsPublic,
						InstanceType:     input.InstanceType,
						OsType:           input.OsType,
						Hostname:         input.Hostname,
						ShellPrompt:      input.ShellPrompt,
						SessionUser:      input.SessionUser,
						RequiredFeatures: input.RequiredFeatures,
						BuildFeatures:    input.BuildFeatures,
						SetupScript:      input.SetupScript,
						MachineApps:      input.MachineApps,
						MachineDisplay:   input.MachineDisplay,
						MachineBoot:      input.MachineBoot,
					}
				},
				DtoToMap: machineTemplateUpdates,
			},
			DefaultIncludes: []string{"CompatibleInstanceTypes"},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Admin): "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "machine-templates",
				EntityName: "MachineTemplate",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List machine templates", Description: "Retrieve every machine template (administrators only)", Tags: []string{"machine-templates"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a machine template", Description: "Retrieve one machine template by ID (administrators only)", Tags: []string{"machine-templates"}, Security: true},
				Create:     &entityManagementInterfaces.SwaggerOperation{Summary: "Create a machine template", Description: "Create a machine template (administrators only)", Tags: []string{"machine-templates"}, Security: true},
				Update:     &entityManagementInterfaces.SwaggerOperation{Summary: "Update a machine template", Description: "Update a machine template (administrators only)", Tags: []string{"machine-templates"}, Security: true},
				Delete:     &entityManagementInterfaces.SwaggerOperation{Summary: "Delete a machine template", Description: "Delete a machine template (administrators only)", Tags: []string{"machine-templates"}, Security: true},
			},
		},
	)
}

func machineTemplateUpdates(input dto.EditMachineTemplateInput) map[string]any {
	updates := make(map[string]any)
	setIfPresent(updates, "name", input.Name)
	setIfPresent(updates, "title", input.Title)
	setIfPresent(updates, "description", input.Description)
	setIfPresent(updates, "is_public", input.IsPublic)
	setIfPresent(updates, "instance_type", input.InstanceType)
	setIfPresent(updates, "os_type", input.OsType)
	setIfPresent(updates, "hostname", input.Hostname)
	setIfPresent(updates, "shell_prompt", input.ShellPrompt)
	setIfPresent(updates, "session_user", input.SessionUser)
	setIfPresent(updates, "required_features", input.RequiredFeatures)
	setIfPresent(updates, "build_features", input.BuildFeatures)
	setIfPresent(updates, "setup_script", input.SetupScript)
	setIfPresent(updates, "machine_apps", input.MachineApps)
	setIfPresent(updates, "machine_display", input.MachineDisplay)
	setIfPresent(updates, "machine_boot", input.MachineBoot)
	if input.OrganizationID != nil {
		updates["organization_id"] = *input.OrganizationID
	}
	return updates
}

func setIfPresent[T any](updates map[string]any, column string, value *T) {
	if value != nil {
		updates[column] = *value
	}
}
