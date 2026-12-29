package controller

import (
	"strings"

	access "soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
)

// ownerReadScopeFor returns the OwnershipConfig that scopes reads of
// entityName, or nil when no owner scoping applies: the entity declares no
// read-scope OwnershipConfig, or the caller is an admin and the config permits
// admin bypass.
func ownerReadScopeFor(roles []string, entityName string) *access.OwnershipConfig {
	config := ems.GlobalEntityRegistrationService.GetOwnershipConfig(entityName)
	if config == nil || !ownershipConfigHasReadOp(config) {
		return nil
	}
	if config.AdminBypass && access.IsAdmin(roles) {
		return nil
	}
	return config
}

// ownershipConfigHasReadOp reports whether the config scopes the read operation.
func ownershipConfigHasReadOp(config *access.OwnershipConfig) bool {
	for _, op := range config.Operations {
		if strings.EqualFold(op, "read") {
			return true
		}
	}
	return false
}
