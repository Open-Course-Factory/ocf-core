package scenarioRegistration

import (
	"net/http"
	"sort"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/scenarios/dto"
	"soli/formations/src/scenarios/models"
)

func RegisterScenario(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.Scenario, dto.CreateScenarioInput, dto.EditScenarioInput, dto.ScenarioOutput](
		service,
		"Scenario",
		entityManagementInterfaces.TypedEntityRegistration[models.Scenario, dto.CreateScenarioInput, dto.EditScenarioInput, dto.ScenarioOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.Scenario, dto.CreateScenarioInput, dto.EditScenarioInput, dto.ScenarioOutput]{
				ModelToDto: func(model *models.Scenario) (dto.ScenarioOutput, error) {
					return ScenarioToOutput(model), nil
				},
				DtoToModel: ScenarioFromCreateInput,
				DtoToMap: func(input dto.EditScenarioInput) map[string]any {
					updates := make(map[string]any)
					if input.Name != nil {
						updates["name"] = *input.Name
					}
					if input.Title != nil {
						updates["title"] = *input.Title
					}
					if input.Description != nil {
						updates["description"] = *input.Description
					}
					if input.Difficulty != nil {
						updates["difficulty"] = *input.Difficulty
					}
					if input.EstimatedTimeMinutes != nil {
						updates["estimated_time_minutes"] = *input.EstimatedTimeMinutes
					}
					if input.InstanceType != nil {
						updates["instance_type"] = *input.InstanceType
					}
					if input.Hostname != nil {
						updates["hostname"] = *input.Hostname
					}
					if input.ShellPrompt != nil {
						updates["shell_prompt"] = *input.ShellPrompt
					}
					if input.OsType != nil {
						updates["os_type"] = *input.OsType
					}
					if input.RequiredFeatures != nil {
						updates["required_features"] = *input.RequiredFeatures
					}
					if input.SourceType != nil {
						updates["source_type"] = *input.SourceType
					}
					if input.GitRepository != nil {
						updates["git_repository"] = *input.GitRepository
					}
					if input.GitBranch != nil {
						updates["git_branch"] = *input.GitBranch
					}
					if input.SourcePath != nil {
						updates["source_path"] = *input.SourcePath
					}
					if input.FlagsEnabled != nil {
						updates["flags_enabled"] = *input.FlagsEnabled
					}
					if input.AllowedFlagPaths != nil {
						updates["allowed_flag_paths"] = *input.AllowedFlagPaths
					}
					if input.DefaultLocale != nil {
						updates["default_locale"] = *input.DefaultLocale
					}
					if input.Locales != nil {
						updates["locales"] = *input.Locales
					}
					if input.CrashTraps != nil {
						updates["crash_traps"] = *input.CrashTraps
					}
					if input.PortExposureAllowed != nil {
						updates["port_exposure_allowed"] = *input.PortExposureAllowed
					}
					if input.Kind != nil {
						updates["kind"] = *input.Kind
					}
					if input.Machine != nil {
						updates["machine"] = *input.Machine
					}
					if input.MachineApps != nil {
						updates["machine_apps"] = *input.MachineApps
					}
					if input.MachineDisplay != nil {
						updates["machine_display"] = *input.MachineDisplay
					}
					if input.MachineBoot != nil {
						updates["machine_boot"] = *input.MachineBoot
					}
					if input.MachineNetwork != nil {
						updates["machine_network"] = *input.MachineNetwork
					}
					if input.Objectives != nil {
						updates["objectives"] = *input.Objectives
					}
					if input.Prerequisites != nil {
						updates["prerequisites"] = *input.Prerequisites
					}
					if input.IntroText != nil {
						updates["intro_text"] = *input.IntroText
					}
					if input.FinishText != nil {
						updates["finish_text"] = *input.FinishText
					}
					if input.OrganizationID != nil {
						updates["organization_id"] = *input.OrganizationID
					}
					if input.IsPublic != nil {
						updates["is_public"] = *input.IsPublic
					}
					if input.SetupScript != nil {
						updates["setup_script"] = *input.SetupScript
					}
					return updates
				},
			},
			SubEntities: []any{models.ScenarioStep{}, models.ScenarioInstanceType{}},
			DefaultIncludes: []string{"Steps.Questions", "CompatibleInstanceTypes"},
			// Archiving retires a scenario without deleting it; the
			// ScenarioArchiveAuthorizationHook gates it on the same manage rule
			// as PATCH and DELETE.
			Archivable: true,
			Roles: entityManagementInterfaces.EntityRoles{
				// Member can GET / PATCH / DELETE — the ScenarioAuthorizationHook
				// gates writes to scenarios the user can manage (creator /
				// org-manager / group-manager via assignment). POST stays
				// admin-only at the platform level; org / group managers create
				// blank scenarios via /organizations/:id/scenarios and
				// /groups/:groupId/scenarios respectively.
				Roles: map[string]string{
					string(authModels.Member): "(" + http.MethodGet + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
					string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
				},
			},
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag:        "scenarios",
				EntityName: "Scenario",
				GetAll: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "List all scenarios",
					Description: "Retrieve all available scenarios",
					Tags:        []string{"scenarios"},
					Security:    true,
				},
				GetOne: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Get a scenario",
					Description: "Retrieve a specific scenario by ID",
					Tags:        []string{"scenarios"},
					Security:    true,
				},
				Create: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Create a scenario",
					Description: "Create a new interactive lab scenario",
					Tags:        []string{"scenarios"},
					Security:    true,
				},
				Update: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Update a scenario",
					Description: "Update an existing scenario",
					Tags:        []string{"scenarios"},
					Security:    true,
				},
				Delete: &entityManagementInterfaces.SwaggerOperation{
					Summary:     "Delete a scenario",
					Description: "Delete a scenario and all its steps",
					Tags:        []string{"scenarios"},
					Security:    true,
				},
			},
		},
	)

	// Register the read-time redactor so the generic GET handlers strip
	// step + question content from non-managers (issue #293).
	service.RegisterDtoRedactor("Scenario", scenarioRedactor)
	service.RegisterListScope("Scenario", scenarioListScope)
}

// ScenarioFromCreateInput is the single CreateScenarioInput -> Scenario mapping, shared by every create path.
func ScenarioFromCreateInput(input dto.CreateScenarioInput) *models.Scenario {
	return &models.Scenario{
		Name:                 input.Name,
		Title:                input.Title,
		Description:          input.Description,
		Difficulty:           input.Difficulty,
		EstimatedTimeMinutes: input.EstimatedTimeMinutes,
		InstanceType:         input.InstanceType,
		Hostname:             input.Hostname,
		ShellPrompt:          input.ShellPrompt,
		OsType:               input.OsType,
		RequiredFeatures:     input.RequiredFeatures,
		SourceType:           input.SourceType,
		GitRepository:        input.GitRepository,
		GitBranch:            input.GitBranch,
		SourcePath:           input.SourcePath,
		FlagsEnabled:         input.FlagsEnabled,
		AllowedFlagPaths:     input.AllowedFlagPaths,
		CrashTraps:           input.CrashTraps,
		PortExposureAllowed:  input.PortExposureAllowed,
		Kind:                 input.Kind,
		Machine:              input.Machine,
		MachineApps:          input.MachineApps,
		MachineDisplay:       input.MachineDisplay,
		MachineBoot:          input.MachineBoot,
		MachineNetwork:       input.MachineNetwork,
		DefaultLocale:        input.DefaultLocale,
		Locales:              input.Locales,
		Objectives:           input.Objectives,
		Prerequisites:        input.Prerequisites,
		IntroText:            input.IntroText,
		FinishText:           input.FinishText,
		OrganizationID:       input.OrganizationID,
		IsPublic:             input.IsPublic,
		SetupScript:          input.SetupScript,
	}
}

// ScenarioToOutput is the one Scenario -> ScenarioOutput mapper, shared by the
// generic entity routes and the custom scenario handlers.
func ScenarioToOutput(model *models.Scenario) dto.ScenarioOutput {
	output := dto.ScenarioOutput{
		ID:             model.ID,
		Name:           model.Name,
		Title:          model.Title,
		Description:    model.Description,
		Difficulty:     model.Difficulty,
		EstimatedTimeMinutes:  model.EstimatedTimeMinutes,
		InstanceType:   model.InstanceType,
		Hostname:       model.Hostname,
		ShellPrompt:    model.ShellPrompt,
		OsType:           model.OsType,
		RequiredFeatures: model.RequiredFeatures,
		SourceType:       model.SourceType,
		GitRepository:  model.GitRepository,
		GitBranch:      model.GitBranch,
		SourcePath:     model.SourcePath,
		FlagsEnabled:     model.FlagsEnabled,
		HasFlagSteps:     model.HasFlagSteps(),
		AllowedFlagPaths: model.AllowedFlagPaths,
		CrashTraps:     model.CrashTraps,
		PortExposureAllowed: model.PortExposureAllowed,
		Kind:           model.Kind,
		Machine:        model.Machine,
		MachineApps:    model.MachineApps,
		MachineDisplay: model.MachineDisplay,
		MachineBoot:    model.MachineBoot,
		MachineNetwork: model.MachineNetwork,
		DefaultLocale:  model.DefaultLocale,
		Locales:        model.Locales,
		Objectives:     model.Objectives,
		Prerequisites:  model.Prerequisites,
		IntroText:      model.IntroText,
		FinishText:     model.FinishText,
		CreatedByID:    model.CreatedByID,
		OrganizationID: model.OrganizationID,
		IsPublic:       model.IsPublic,
		CanManage:      true, // settled by scenarioRedactor and OrgListScenarios
		CanRun:         true, // cleared by scenarioRedactor when it strips the row
		SetupScript:    model.SetupScript,
		ArchivedAt:     model.ArchivedAt,
		CreatedAt:      model.CreatedAt,
		UpdatedAt:      model.UpdatedAt,
	}

	if len(model.Steps) > 0 {
		steps := make([]dto.ScenarioStepOutput, 0, len(model.Steps))
		for _, step := range model.Steps {
			stepDto := dto.ScenarioStepOutput{
				ID:                 step.ID,
				ScenarioID:         step.ScenarioID,
				Order:              step.Order,
				Title:              step.Title,
				StepType:           step.StepType,
				ShowImmediateFeedback: step.ShowImmediateFeedback,
				QuizScoringMode:    step.ScoringMode(),
				QuizWrongPenalty:   step.WrongPenalty(),
				TextContent:        step.TextContent,
				HintContent:        step.HintContent,
				HasFlag:            step.HasFlag,
				FlagPath:           step.FlagPath,
				FlagLevel:          step.FlagLevel,
				CreatedAt:          step.CreatedAt,
				UpdatedAt:          step.UpdatedAt,
			}
			if len(step.Questions) > 0 {
				// GORM's nested Preload ("Steps.Questions")
				// doesn't apply ordering. Sort here so the
				// editor and player see questions in
				// author-defined order.
				sortedQuestions := make([]models.ScenarioStepQuestion, len(step.Questions))
				copy(sortedQuestions, step.Questions)
				sort.SliceStable(sortedQuestions, func(i, j int) bool {
					return sortedQuestions[i].Order < sortedQuestions[j].Order
				})
				questions := make([]dto.ScenarioStepQuestionOutput, 0, len(sortedQuestions))
				for _, q := range sortedQuestions {
					questions = append(questions, dto.ScenarioStepQuestionOutput{
						ID:            q.ID,
						StepID:        q.StepID,
						Order:         q.Order,
						QuestionText:  q.QuestionText,
						QuestionType:  q.QuestionType,
						Options:       q.Options,
						CorrectAnswer: q.CorrectAnswer,
						Explanation:   q.Explanation,
						Points:        q.Points,
						CreatedAt:     q.CreatedAt,
						UpdatedAt:     q.UpdatedAt,
					})
				}
				stepDto.Questions = questions
			}
			steps = append(steps, stepDto)
		}
		output.Steps = steps
	}

	if len(model.CompatibleInstanceTypes) > 0 {
		types := make([]dto.ScenarioInstanceTypeOutput, 0, len(model.CompatibleInstanceTypes))
		for _, t := range model.CompatibleInstanceTypes {
			types = append(types, dto.ScenarioInstanceTypeOutput{
				ID:           t.ID,
				ScenarioID:   t.ScenarioID,
				InstanceType: t.InstanceType,
				OsType:       t.OsType,
				Priority:     t.Priority,
				CreatedAt:    t.CreatedAt,
				UpdatedAt:    t.UpdatedAt,
			})
		}
		output.CompatibleInstanceTypes = types
	}

	return output
}
