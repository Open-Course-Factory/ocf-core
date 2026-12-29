package controller

import (
	authInterfaces "soli/formations/src/auth/interfaces"
	ems "soli/formations/src/entityManagement/entityManagementService"
	"soli/formations/src/entityManagement/services"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type GenericController interface {
	AddEntity(ctx *gin.Context)
	GetEntity(ctx *gin.Context)
	GetEntities(ctx *gin.Context)
	DeleteEntity(ctx *gin.Context, scoped bool)
	EditEntity(ctx *gin.Context)
}

type genericController struct {
	genericService            services.GenericService
	entityRegistrationService *ems.EntityRegistrationService
	enforcer                  authInterfaces.EnforcerInterface
	db                        *gorm.DB
}

// NewGenericController creates a new generic controller with the given database and enforcer.
// The enforcer parameter can be nil for testing purposes.
func NewGenericController(db *gorm.DB, enforcer authInterfaces.EnforcerInterface) GenericController {
	controller := &genericController{
		genericService:            services.NewGenericService(db, enforcer),
		entityRegistrationService: ems.GlobalEntityRegistrationService,
		enforcer:                  enforcer,
		db:                        db,
	}

	return controller
}

// GetEntityNameFromPath resolves the registered entity mounted under the path.
// An unregistered path returns its segment as is, which names no entity: a
// guessed singular could name the wrong one ("usage-metrics" is not
// "UsageMetric").
func GetEntityNameFromPath(path string) string {
	segment := prepareEntityName(path)
	if name, ok := ems.GlobalEntityRegistrationService.EntityNameByBasePath("/" + segment); ok {
		return name
	}
	return segment
}

// GetResourceNameFromPath is the base path, without its slash, of the entity
// mounted under the path: the one its Casbin policies are written for.
func GetResourceNameFromPath(path string) string {
	return strings.TrimPrefix(ems.ResourceBasePath(GetEntityNameFromPath(path)), "/")
}

func prepareEntityName(path string) string {
	path = strings.TrimRight(path, "/")

	segments := strings.Split(path, "/")
	segment := ""

	if len(segments) > 3 {
		segment = segments[3]
	} else {
		segment = segments[1]
	}
	return segment
}
