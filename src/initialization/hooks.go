package initialization

import (
	courseHooks "soli/formations/src/courses/hooks"
	emailHooks "soli/formations/src/email/hooks"
	ems "soli/formations/src/entityManagement/entityManagementService"
	groupHooks "soli/formations/src/groups/hooks"
	organizationHooks "soli/formations/src/organizations/hooks"
	organizationServices "soli/formations/src/organizations/services"
	scenarioHooks "soli/formations/src/scenarios/hooks"
	terminalHooks "soli/formations/src/terminalTrainer/hooks"

	"gorm.io/gorm"
)

// InitHooks registers every module's hooks, then the ownership hooks the
// entities' OwnershipConfig declare, so it runs after RegisterEntities. main.go
// and the registry guards in tests/authorization both call it, so the tests
// boot the hooks production boots. accounts lifts an offboarding block when a
// membership is created.
func InitHooks(db *gorm.DB, accounts organizationServices.AccountForbidder) {
	courseHooks.InitCourseHooks(db)
	emailHooks.InitEmailHooks(db)
	groupHooks.InitGroupHooks(db)
	organizationHooks.InitOrganizationHooks(db, accounts)
	terminalHooks.InitTerminalHooks(db)
	scenarioHooks.InitScenarioHooks(db)
	ems.RegisterOwnershipHooks(db)
	ems.GlobalEntityRegistrationService.WarnArchivableEntitiesWithoutBeforeArchiveHook()
	ems.GlobalEntityRegistrationService.WarnMemberWritesWithoutBeforeHook()
}
