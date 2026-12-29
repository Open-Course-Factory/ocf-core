package scenarioRegistration

import (
	"net/http"

	authModels "soli/formations/src/auth/models"
	sqldb "soli/formations/src/db"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func RegisterScenarioAssignment(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.ScenarioAssignment, dto.CreateScenarioAssignmentInput, dto.EditScenarioAssignmentInput, dto.ScenarioAssignmentOutput](
		service,
		"ScenarioAssignment",
		entityManagementInterfaces.TypedEntityRegistration[models.ScenarioAssignment, dto.CreateScenarioAssignmentInput, dto.EditScenarioAssignmentInput, dto.ScenarioAssignmentOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.ScenarioAssignment, dto.CreateScenarioAssignmentInput, dto.EditScenarioAssignmentInput, dto.ScenarioAssignmentOutput]{
				ModelToDto: func(model *models.ScenarioAssignment) (dto.ScenarioAssignmentOutput, error) {
					output := dto.ScenarioAssignmentOutput{
						ID:             model.ID,
						ScenarioID:     model.ScenarioID,
						GroupID:        model.GroupID,
						OrganizationID: model.OrganizationID,
						Scope:          model.Scope,
						CreatedByID:    model.CreatedByID,
						StartDate:      model.StartDate,
						Deadline:       model.Deadline,
						IsActive:       model.IsActive,
						Backend:        model.Backend,
						CourseName:     model.CourseName,
						ResultsPublishedAt: model.ResultsPublishedAt,
						StepGate:       model.StepGate,
						RemovedFromPath:    model.RemovedFromPath,
						CreatedAt:      model.CreatedAt,
						UpdatedAt:      model.UpdatedAt,
					}

					if model.Scenario.ID.String() != "00000000-0000-0000-0000-000000000000" {
						machine, err := model.Scenario.Template()
						if err != nil {
							return output, err
						}
						scenarioOutput := dto.ScenarioOutput{
							ID:                   model.Scenario.ID,
							Name:                 model.Scenario.Name,
							Title:                model.Scenario.Title,
							Description:          model.Scenario.Description,
							Difficulty:           model.Scenario.Difficulty,
							TagKeys:              append([]string{}, model.Scenario.TagKeys...),
							Tags:                 []dto.LabTagRef{},
							EstimatedTimeMinutes: model.Scenario.EstimatedTimeMinutes,
							InstanceType:         machine.InstanceType,
							OsType:               machine.OsType,
							SourceType:           model.Scenario.SourceType,
							CreatedByID:          model.Scenario.CreatedByID,
							OrganizationID:       model.Scenario.OrganizationID,
							CreatedAt:            model.Scenario.CreatedAt,
							UpdatedAt:            model.Scenario.UpdatedAt,
						}
						output.Scenario = &scenarioOutput
					}

					if model.LearningPathID != nil {
						output.PathPlace = &dto.PathPlace{LearningPathID: *model.LearningPathID}
					}
					return output, nil
				},
				DtoToModel: func(input dto.CreateScenarioAssignmentInput) *models.ScenarioAssignment {
					return &models.ScenarioAssignment{
						ScenarioID:     input.ScenarioID,
						GroupID:        input.GroupID,
						OrganizationID: input.OrganizationID,
						Scope:          input.Scope,
						StartDate:      input.StartDate,
						Deadline:       input.Deadline,
						IsActive:       input.IsActive,
						Backend:        input.Backend,
						CourseName:     input.CourseName,
					}
				},
				DtoToMap: func(input dto.EditScenarioAssignmentInput) map[string]any {
					updates := make(map[string]any)
					if input.StartDate != nil {
						updates["start_date"] = *input.StartDate
					}
					if input.Deadline != nil {
						updates["deadline"] = *input.Deadline
					}
					if input.IsActive != nil {
						updates["is_active"] = *input.IsActive
					}
					if input.Backend != nil {
						updates["backend"] = *input.Backend
					}
					if input.CourseName != nil {
						updates["course_name"] = *input.CourseName
					}
					return updates
				},
			},
			DefaultIncludes: []string{"Scenario", "Scenario.Machines.MachineTemplate"},
			Computed:        assignmentComputed,
			Roles: entityManagementInterfaces.EntityRoles{
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
					string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "scenario-assignments",
				EntityName: "ScenarioAssignment",
				GetAll: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "List all scenario assignments",
					Description: "Retrieve all scenario assignments",
					Tags:        []string{"scenario-assignments"},
					Security:    true,
				},
				GetOne: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Get a scenario assignment",
					Description: "Retrieve a specific scenario assignment by ID",
					Tags:        []string{"scenario-assignments"},
					Security:    true,
				},
				Create: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Create a scenario assignment",
					Description: "Assign a scenario to a group or organization",
					Tags:        []string{"scenario-assignments"},
					Security:    true,
				},
				Update: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Update a scenario assignment",
					Description: "Update an existing scenario assignment",
					Tags:        []string{"scenario-assignments"},
					Security:    true,
				},
				Delete: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Delete a scenario assignment",
					Description: "Delete a scenario assignment",
					Tags:        []string{"scenario-assignments"},
					Security:    true,
				},
			},
		},
	)
	service.RegisterListScope("ScenarioAssignment", scenarioAssignmentListScope)
}

// assignmentComputed fills what a page of assignments needs besides its rows:
// the labs' tags and each lab's place in its path.
func assignmentComputed(c *gin.Context, items []*dto.ScenarioAssignmentOutput) error {
	if err := placeAssignmentsInTheirPaths(items); err != nil {
		return err
	}
	return assignmentScenarioTagsComputed(c, items)
}

// placeAssignmentsInTheirPaths gives each assignment of a path its place in
// it, so a co-trainer who may not read a class's private path still sees it.
func placeAssignmentsInTheirPaths(items []*dto.ScenarioAssignmentOutput) error {
	var pathIDs []uuid.UUID
	for _, item := range items {
		if item.PathPlace != nil {
			pathIDs = append(pathIDs, item.LearningPathID)
		}
	}
	places, err := services.LoadPathPlaces(sqldb.DB, pathIDs)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.PathPlace != nil {
			item.PathPlace = places.Of(&item.LearningPathID, item.ScenarioID)
		}
	}
	return nil
}
