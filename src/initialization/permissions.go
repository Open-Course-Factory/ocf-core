package initialization

import (
	adminUsersController "soli/formations/src/admin/routes/adminUsersRoutes"
	"soli/formations/src/auth/interfaces"
	impersonationController "soli/formations/src/auth/routes/impersonationRoutes"
	securityAdminController "soli/formations/src/auth/routes/securityAdminRoutes"
	userController "soli/formations/src/auth/routes/usersRoutes"
	brandingRoutes "soli/formations/src/configuration/routes/brandingRoutes"
	featureRoutes "soli/formations/src/configuration/routes/featureRoutes"
	courseController "soli/formations/src/courses/routes/courseRoutes"
	observabilityController "soli/formations/src/observability/routes"
	organizationController "soli/formations/src/organizations/routes"
	paymentController "soli/formations/src/payment/routes"
	scenarioController "soli/formations/src/scenarios/routes"
	terminalController "soli/formations/src/terminalTrainer/routes"
)

// RegisterPermissions runs every module's permission declarations. main.go and
// the strict permission test both call it, so the routes CI validates are the
// routes production registers: a hand-copied list in the test once missed the
// branding module.
func RegisterPermissions(enforcer interfaces.EnforcerInterface) {
	userController.RegisterAuthPermissions(enforcer)
	userController.RegisterUserPermissions(enforcer)
	userController.RegisterFeedbackPermissions(enforcer)
	terminalController.RegisterTerminalPermissions(enforcer)
	securityAdminController.RegisterSecurityAdminPermissions(enforcer)
	scenarioController.RegisterScenarioPermissions(enforcer)
	courseController.RegisterCoursePermissions(enforcer)
	paymentController.RegisterPaymentPermissions(enforcer)
	paymentController.RegisterAdminStripePermissions(enforcer)
	organizationController.RegisterOrganizationPermissions(enforcer)
	impersonationController.RegisterImpersonationPermissions(enforcer)
	adminUsersController.RegisterPermissions(enforcer)
	observabilityController.RegisterPermissions(enforcer)
	brandingRoutes.RegisterBrandingPermissions(enforcer)
	featureRoutes.RegisterPublicFeaturePermissions(enforcer)
}
