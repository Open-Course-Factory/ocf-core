package scenarioRegistration

import (
	"net/http"

	"soli/formations/src/auth/access"
	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	groupServices "soli/formations/src/groups/services"
	"soli/formations/src/scenarios/dto"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	"soli/formations/src/scenarios/models"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// labPartRoles: Members write a lab's machines, switches and cables; the
// lab topology hooks hold every write to the lab's managers and to the
// multi_machine_labs switch.
var labPartRoles = entityManagementInterfaces.EntityRoles{
	Roles: map[string]string{
		string(authModels.Member): "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
		string(authModels.Admin):  "(" + http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete + ")",
	},
}

func labPartSwagger(tag, entity, label string) *entityManagementInterfaces.EntitySwaggerConfig {
	op := func(summary string) *entityManagementInterfaces.SwaggerOperation {
		return &entityManagementInterfaces.SwaggerOperation{Summary: summary, Description: summary, Tags: []string{tag}, Security: true}
	}
	return &entityManagementInterfaces.EntitySwaggerConfig{
		Tag: tag, EntityName: entity,
		GetAll: op("List lab " + label + "s"), GetOne: op("Get a lab " + label),
		Create: op("Add a " + label + " to a lab"), Update: op("Update a lab " + label), Delete: op("Remove a " + label + " from a lab"),
	}
}

// labPartReadScope holds the list and GET /:id of a lab part (a machine,
// switch, cable or step) to the parts of the labs the caller may see
// (readableLabIDs).
func labPartReadScope(model any) ems.ListScope {
	return func(c *gin.Context, db *gorm.DB) ([]string, error) {
		if access.IsAdmin(readRoles(c)) {
			return nil, nil
		}
		labIDs, err := readableLabIDs(c, db)
		if err != nil || len(labIDs) == 0 {
			return []string{}, err
		}
		var ids []string
		err = db.Model(model).Where("scenario_id IN ?", labIDs).Pluck("id", &ids).Error
		return ids, err
	}
}

// readableLabIDs are the labs the caller may see (CanSeeScenario, the rule of
// the lab list): the one the request filters on when it names one, which
// spares weighing every lab of the platform, else ListableScenarioIDs.
func readableLabIDs(c *gin.Context, db *gorm.DB) ([]string, error) {
	groupService, userID := groupServices.NewGroupService(db), c.GetString("userId")
	labID, err := uuid.Parse(c.Query("scenario_id"))
	if err != nil {
		return scenarioHooks.ListableScenarioIDs(db, groupService, userID)
	}
	var lab models.Scenario
	if err := db.Select("id", "created_by_id", "organization_id", "is_public", "archived_at").Limit(1).Find(&lab, "id = ?", labID).Error; err != nil || lab.ID == uuid.Nil {
		return nil, err
	}
	visible, err := scenarioHooks.CanSeeScenario(db, groupService, &lab, userID)
	if err != nil || !visible {
		return nil, err
	}
	return []string{labID.String()}, nil
}

func RegisterScenarioMachine(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.ScenarioMachine, dto.CreateScenarioMachineInput, dto.EditScenarioMachineInput, dto.ScenarioMachineOutput](
		service, "ScenarioMachine",
		entityManagementInterfaces.TypedEntityRegistration[models.ScenarioMachine, dto.CreateScenarioMachineInput, dto.EditScenarioMachineInput, dto.ScenarioMachineOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.ScenarioMachine, dto.CreateScenarioMachineInput, dto.EditScenarioMachineInput, dto.ScenarioMachineOutput]{
				ModelToDto: func(m *models.ScenarioMachine) (dto.ScenarioMachineOutput, error) {
					return dto.ScenarioMachineOutput{ID: m.ID, ScenarioID: m.ScenarioID, Name: m.Name, MachineTemplateID: m.MachineTemplateID,
						Order: m.Order, SetupScript: m.SetupScript, X: m.X, Y: m.Y, Color: m.Color, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt}, nil
				},
				DtoToModel: func(in dto.CreateScenarioMachineInput) *models.ScenarioMachine {
					return &models.ScenarioMachine{ScenarioID: in.ScenarioID, Name: in.Name, MachineTemplateID: in.MachineTemplateID,
						Order: in.Order, SetupScript: in.SetupScript, X: in.X, Y: in.Y, Color: in.Color}
				},
				DtoToMap: func(in dto.EditScenarioMachineInput) map[string]any {
					updates := map[string]any{}
					setUpdate(updates, "name", in.Name)
					setUpdate(updates, "machine_template_id", in.MachineTemplateID)
					setUpdate(updates, "order", in.Order)
					setUpdate(updates, "setup_script", in.SetupScript)
					setUpdate(updates, "color", in.Color)
					setUpdate(updates, "x", in.X)
					setUpdate(updates, "y", in.Y)
					return updates
				},
			},
			Roles:         labPartRoles,
			SwaggerConfig: labPartSwagger("scenario-machines", "ScenarioMachine", "machine"),
		},
	)
	service.RegisterReadScope("ScenarioMachine", labPartReadScope(&models.ScenarioMachine{}))
	service.RegisterDtoRedactor("ScenarioMachine", labMachineRedactor)
}

// labMachineRedactor empties what the lab adds to its machine for a reader who
// may not run the lab, as scenarioRedactor does its setup script: it may hold
// the answers.
func labMachineRedactor(c *gin.Context, dtoPtr any, db *gorm.DB) error {
	return redactUnlessManager(c, dtoPtr, db, "labMachineRedactor",
		func(db *gorm.DB, output *dto.ScenarioMachineOutput) (*models.Scenario, error) {
			var lab models.Scenario
			err := db.First(&lab, "id = ?", output.ScenarioID).Error
			return &lab, err
		},
		func(output *dto.ScenarioMachineOutput) { output.SetupScript = "" })
}

func RegisterScenarioSwitch(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.ScenarioSwitch, dto.CreateScenarioSwitchInput, dto.EditScenarioSwitchInput, dto.ScenarioSwitchOutput](
		service, "ScenarioSwitch",
		entityManagementInterfaces.TypedEntityRegistration[models.ScenarioSwitch, dto.CreateScenarioSwitchInput, dto.EditScenarioSwitchInput, dto.ScenarioSwitchOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.ScenarioSwitch, dto.CreateScenarioSwitchInput, dto.EditScenarioSwitchInput, dto.ScenarioSwitchOutput]{
				ModelToDto: func(s *models.ScenarioSwitch) (dto.ScenarioSwitchOutput, error) {
					return dto.ScenarioSwitchOutput{ID: s.ID, ScenarioID: s.ScenarioID, Name: s.Name, Kind: s.Kind,
						X: s.X, Y: s.Y, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}, nil
				},
				DtoToModel: func(in dto.CreateScenarioSwitchInput) *models.ScenarioSwitch {
					kind := in.Kind
					if kind == "" {
						kind = models.SwitchKindLab
					}
					return &models.ScenarioSwitch{ScenarioID: in.ScenarioID, Name: in.Name, Kind: kind, X: in.X, Y: in.Y}
				},
				DtoToMap: func(in dto.EditScenarioSwitchInput) map[string]any {
					updates := map[string]any{}
					setUpdate(updates, "name", in.Name)
					setUpdate(updates, "kind", in.Kind)
					setUpdate(updates, "x", in.X)
					setUpdate(updates, "y", in.Y)
					return updates
				},
			},
			Roles:         labPartRoles,
			SwaggerConfig: labPartSwagger("scenario-switches", "ScenarioSwitch", "switch"),
		},
	)
	service.RegisterReadScope("ScenarioSwitch", labPartReadScope(&models.ScenarioSwitch{}))
}

func RegisterScenarioCable(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.ScenarioCable, dto.CreateScenarioCableInput, dto.EditScenarioCableInput, dto.ScenarioCableOutput](
		service, "ScenarioCable",
		entityManagementInterfaces.TypedEntityRegistration[models.ScenarioCable, dto.CreateScenarioCableInput, dto.EditScenarioCableInput, dto.ScenarioCableOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.ScenarioCable, dto.CreateScenarioCableInput, dto.EditScenarioCableInput, dto.ScenarioCableOutput]{
				ModelToDto: func(c *models.ScenarioCable) (dto.ScenarioCableOutput, error) {
					return dto.ScenarioCableOutput{ID: c.ID, ScenarioID: c.ScenarioID, MachineID: c.MachineID, Port: c.Port,
						SwitchID: c.SwitchID, Vlan: c.Vlan, TaggedVlans: c.TaggedVlans,
						MachineSide: c.MachineSide, SwitchSide: c.SwitchSide, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}, nil
				},
				DtoToModel: func(in dto.CreateScenarioCableInput) *models.ScenarioCable {
					return &models.ScenarioCable{ScenarioID: in.ScenarioID, MachineID: in.MachineID, Port: in.Port,
						SwitchID: in.SwitchID, Vlan: in.Vlan, TaggedVlans: in.TaggedVlans, MachineSide: in.MachineSide, SwitchSide: in.SwitchSide}
				},
				DtoToMap: func(in dto.EditScenarioCableInput) map[string]any {
					updates := map[string]any{}
					setUpdate(updates, "machine_id", in.MachineID)
					setUpdate(updates, "port", in.Port)
					setUpdate(updates, "switch_id", in.SwitchID)
					setUpdate(updates, "vlan", in.Vlan)
					setUpdate(updates, "tagged_vlans", in.TaggedVlans)
					setUpdate(updates, "machine_side", in.MachineSide)
					setUpdate(updates, "switch_side", in.SwitchSide)
					return updates
				},
			},
			Roles:         labPartRoles,
			SwaggerConfig: labPartSwagger("scenario-cables", "ScenarioCable", "cable"),
		},
	)
	service.RegisterReadScope("ScenarioCable", labPartReadScope(&models.ScenarioCable{}))
}
