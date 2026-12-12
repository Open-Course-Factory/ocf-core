package swagger

import (
	"log"

	access "soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"

	"github.com/gin-gonic/gin"
)

// registerDeclaredEntityRoutes mounts the CRUD routes of an entity that
// declares Access: an operation is mounted iff it has a rule, and it requires a
// login unless its rule admits anonymous callers. SwaggerConfig plays no part.
func (srg *SwaggerRouteGenerator) registerDeclaredEntityRoutes(router *gin.RouterGroup, entityName string, declared access.EntityAccess, authMiddleware gin.HandlerFunc, identifyMiddleware gin.HandlerFunc) {
	basePath := ems.ResourceBasePath(entityName)
	controller := srg.genericController
	operations := []struct {
		method, path string
		handler      gin.HandlerFunc
	}{
		{"GET", "", controller.GetEntities},
		{"GET", "/:id", controller.GetEntity},
		{"POST", "", controller.AddEntity},
		{"PATCH", "/:id", controller.EditEntity},
		{"DELETE", "/:id", func(ctx *gin.Context) { controller.DeleteEntity(ctx, true) }},
	}
	for _, op := range operations {
		rule := declared.RuleFor(op.method)
		if rule == nil {
			continue
		}
		guard := authMiddleware
		if rule.AdmitsAnonymous() {
			// Still identify a caller who sends a token, so an administrator
			// is recognised on a public read (#444).
			guard = identifyMiddleware
		}
		router.Handle(op.method, basePath+op.path, guard, op.handler)
		log.Printf("  ✅ %s %s%s (%s)", op.method, basePath, op.path, entityName)
	}
}
