package terminalRegistration

import (
	"net/http"

	authModels "soli/formations/src/auth/models"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"

	"github.com/lib/pq"
)

// RegisterLocalMachineRelays registers the relay pools, the relays and their
// connection log: platform operators only.
func RegisterLocalMachineRelays(service *ems.EntityRegistrationService) {
	registerLocalMachineRelayPool(service)
	registerLocalMachineRelay(service)
	registerLocalMachineRelayConnection(service)
}

func operatorRoles(adminMethods string) entityManagementInterfaces.EntityRoles {
	return entityManagementInterfaces.EntityRoles{Roles: map[string]string{
		string(authModels.Member): "()",
		string(authModels.Admin):  "(" + adminMethods + ")",
	}}
}

const operatorWrites = http.MethodGet + "|" + http.MethodPost + "|" + http.MethodPatch + "|" + http.MethodDelete

func operatorSwagger(tag, entity, what string) *entityManagementInterfaces.EntitySwaggerConfig {
	op := func(summary string) *entityManagementInterfaces.SwaggerOperation {
		return &entityManagementInterfaces.SwaggerOperation{Summary: summary, Description: summary + " (platform operators only)", Tags: []string{tag}, Security: true}
	}
	return &entityManagementInterfaces.EntitySwaggerConfig{
		Tag: tag, EntityName: entity,
		GetAll: op("List " + what + "s"), GetOne: op("Get a " + what),
		Create: op("Create a " + what), Update: op("Update a " + what), Delete: op("Delete a " + what),
	}
}

func registerLocalMachineRelayPool(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.LocalMachineRelayPool, dto.CreateLocalMachineRelayPoolInput, dto.UpdateLocalMachineRelayPoolInput, dto.LocalMachineRelayPoolOutput](
		service, "LocalMachineRelayPool",
		entityManagementInterfaces.TypedEntityRegistration[models.LocalMachineRelayPool, dto.CreateLocalMachineRelayPoolInput, dto.UpdateLocalMachineRelayPoolInput, dto.LocalMachineRelayPoolOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.LocalMachineRelayPool, dto.CreateLocalMachineRelayPoolInput, dto.UpdateLocalMachineRelayPoolInput, dto.LocalMachineRelayPoolOutput]{
				ModelToDto: func(pool *models.LocalMachineRelayPool) (dto.LocalMachineRelayPoolOutput, error) {
					return dto.LocalMachineRelayPoolOutput{
						ID: pool.ID, Name: pool.Name, OrganizationIDs: pool.OrganizationIDs,
						IsDefault: pool.IsDefault, CreatedAt: pool.CreatedAt,
					}, nil
				},
				DtoToModel: func(input dto.CreateLocalMachineRelayPoolInput) *models.LocalMachineRelayPool {
					return &models.LocalMachineRelayPool{Name: input.Name, OrganizationIDs: input.OrganizationIDs, IsDefault: input.IsDefault}
				},
				DtoToMap: func(input dto.UpdateLocalMachineRelayPoolInput) map[string]any {
					updates := map[string]any{}
					if input.Name != nil {
						updates["name"] = *input.Name
					}
					if input.OrganizationIDs != nil {
						updates["organization_ids"] = pq.StringArray(*input.OrganizationIDs)
					}
					if input.IsDefault != nil {
						updates["is_default"] = *input.IsDefault
					}
					return updates
				},
			},
			Roles:         operatorRoles(operatorWrites),
			SwaggerConfig: operatorSwagger("local-machine-relay-pools", "LocalMachineRelayPool", "local machine relay pool"),
		},
	)
}

func registerLocalMachineRelay(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.LocalMachineRelay, dto.CreateLocalMachineRelayInput, dto.UpdateLocalMachineRelayInput, dto.LocalMachineRelayOutput](
		service, "LocalMachineRelay",
		entityManagementInterfaces.TypedEntityRegistration[models.LocalMachineRelay, dto.CreateLocalMachineRelayInput, dto.UpdateLocalMachineRelayInput, dto.LocalMachineRelayOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.LocalMachineRelay, dto.CreateLocalMachineRelayInput, dto.UpdateLocalMachineRelayInput, dto.LocalMachineRelayOutput]{
				ModelToDto: func(relay *models.LocalMachineRelay) (dto.LocalMachineRelayOutput, error) {
					return dto.LocalMachineRelayOutput{
						ID: relay.ID, PoolID: relay.PoolID, URL: relay.URL, EgressAddress: relay.EgressAddress,
						Enabled: relay.Enabled, Key: relay.Key, CreatedAt: relay.CreatedAt,
					}, nil
				},
				DtoToModel: func(input dto.CreateLocalMachineRelayInput) *models.LocalMachineRelay {
					relay := &models.LocalMachineRelay{
						PoolID: input.PoolID, URL: input.URL, EgressAddress: input.EgressAddress,
						Enabled: input.Enabled == nil || *input.Enabled,
					}
					models.NewLocalMachineRelayKey(relay)
					return relay
				},
				DtoToMap: func(input dto.UpdateLocalMachineRelayInput) map[string]any {
					updates := map[string]any{}
					if input.URL != nil {
						updates["url"] = *input.URL
					}
					if input.EgressAddress != nil {
						updates["egress_address"] = *input.EgressAddress
					}
					if input.Enabled != nil {
						updates["enabled"] = *input.Enabled
					}
					return updates
				},
			},
			Roles:         operatorRoles(operatorWrites),
			SwaggerConfig: operatorSwagger("local-machine-relays", "LocalMachineRelay", "local machine relay"),
		},
	)
}

// The connection log is written by the relays alone (POST
// /local-machine-relays/logs) and deleted by its retention job alone.
func registerLocalMachineRelayConnection(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.LocalMachineRelayConnection, dto.LocalMachineRelayConnectionOutput, dto.LocalMachineRelayConnectionOutput, dto.LocalMachineRelayConnectionOutput](
		service, "LocalMachineRelayConnection",
		entityManagementInterfaces.TypedEntityRegistration[models.LocalMachineRelayConnection, dto.LocalMachineRelayConnectionOutput, dto.LocalMachineRelayConnectionOutput, dto.LocalMachineRelayConnectionOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.LocalMachineRelayConnection, dto.LocalMachineRelayConnectionOutput, dto.LocalMachineRelayConnectionOutput, dto.LocalMachineRelayConnectionOutput]{
				ModelToDto: func(c *models.LocalMachineRelayConnection) (dto.LocalMachineRelayConnectionOutput, error) {
					return dto.LocalMachineRelayConnectionOutput{
						ID: c.ID, RelayID: c.RelayID, EgressIP: c.EgressIP, StartedAt: c.StartedAt, EndedAt: c.EndedAt,
						TerminalID: c.TerminalID, UserID: c.UserID, OrgID: c.OrgID, ClientIP: c.ClientIP, ClientPort: c.ClientPort,
						DestName: c.DestName, DestIP: c.DestIP, DestPort: c.DestPort, Transport: c.Transport,
						BytesUp: c.BytesUp, BytesDown: c.BytesDown, Verdict: c.Verdict, Reason: c.Reason,
					}, nil
				},
				DtoToModel: func(dto.LocalMachineRelayConnectionOutput) *models.LocalMachineRelayConnection {
					return &models.LocalMachineRelayConnection{}
				},
			},
			Roles: operatorRoles(http.MethodGet),
			SwaggerConfig: &entityManagementInterfaces.EntitySwaggerConfig{
				Tag: "local-machine-relay-connections", EntityName: "LocalMachineRelayConnection",
				GetAll: &entityManagementInterfaces.SwaggerOperation{Summary: "List relay connection records", Description: "The connections relays carried or refused for machines in learners' browsers (platform operators only)", Tags: []string{"local-machine-relay-connections"}, Security: true},
				GetOne: &entityManagementInterfaces.SwaggerOperation{Summary: "Get a relay connection record", Description: "One connection a relay carried or refused (platform operators only)", Tags: []string{"local-machine-relay-connections"}, Security: true},
			},
		},
	)
}
