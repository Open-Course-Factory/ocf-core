package test_tools

import entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"

// CRUDSwaggerConfig mounts every CRUD route of a test entity without Access,
// each behind a login.
func CRUDSwaggerConfig(tag string) entityManagementInterfaces.EntitySwaggerConfig {
	operation := func() *entityManagementInterfaces.SwaggerOperation {
		return &entityManagementInterfaces.SwaggerOperation{Tags: []string{tag}, Security: true}
	}
	return entityManagementInterfaces.EntitySwaggerConfig{
		Tag: tag, GetAll: operation(), GetOne: operation(), Create: operation(), Update: operation(), Delete: operation(),
	}
}
