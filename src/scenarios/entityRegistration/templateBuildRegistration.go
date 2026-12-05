package scenarioRegistration

import (
	"net/http"
	"time"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
)

// templateBuildNoWrite stands for the create and edit inputs of template
// builds: only the server writes them.
type templateBuildNoWrite struct{}

// TemplateBuildOutput is a template build as an administrator reads it.
type TemplateBuildOutput struct {
	ID        uuid.UUID `json:"id"`
	Hash      string    `json:"hash"`
	Backend   string    `json:"backend"`
	Status    string    `json:"status"`
	Message   string    `json:"message,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RegisterTemplateBuild lets platform administrators read every template
// build. Template readers see a template's own builds in the template
// (MachineTemplateOutput.Builds); only the server writes them.
func RegisterTemplateBuild(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.TemplateBuild, templateBuildNoWrite, templateBuildNoWrite, TemplateBuildOutput](
		service,
		"TemplateBuild",
		entityManagementInterfaces.TypedEntityRegistration[models.TemplateBuild, templateBuildNoWrite, templateBuildNoWrite, TemplateBuildOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.TemplateBuild, templateBuildNoWrite, templateBuildNoWrite, TemplateBuildOutput]{
				ModelToDto: func(model *models.TemplateBuild) (TemplateBuildOutput, error) {
					return TemplateBuildOutput{ID: model.ID, Hash: model.Hash, Backend: model.Backend, Status: model.Status,
						Message: model.Message, UpdatedAt: model.UpdatedAt}, nil
				},
			},
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{string(authModels.Admin): "(" + http.MethodGet + ")"},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "template-builds",
				EntityName: "TemplateBuild",
				GetAll:     &entityManagementInterfaces.SwaggerOperation{Summary: "List template builds", Description: "Every backend's build of every recipe (administrators only)", Tags: []string{"template-builds"}, Security: true},
				GetOne:     &entityManagementInterfaces.SwaggerOperation{Summary: "Get a template build", Description: "One backend's build of a recipe (administrators only)", Tags: []string{"template-builds"}, Security: true},
			},
		},
	)
}
