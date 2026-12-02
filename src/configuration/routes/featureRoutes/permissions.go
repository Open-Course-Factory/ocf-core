package featureRoutes

import (
	"soli/formations/src/auth/access"
	"soli/formations/src/auth/interfaces"
)

func RegisterPublicFeaturePermissions(enforcer interfaces.EnforcerInterface) {
	access.RegisterEnforced(enforcer, "Features",
		access.RoutePermission{
			Path: "/api/v1/public-features", Method: "GET", NoGateway: true,
			Role: access.RoleMember, Access: access.AccessRule{Type: access.Public},
			Description: "View the feature flags opened to visitors (no sign-in needed)",
		},
	)
}
