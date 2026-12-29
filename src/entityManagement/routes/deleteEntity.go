package controller

import (
	stderrors "errors"
	"net/http"

	"soli/formations/src/auth/errors"
	entityErrors "soli/formations/src/entityManagement/errors"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func (genericController genericController) DeleteEntity(ctx *gin.Context, scoped bool) {

	id, parseErr := uuid.Parse(ctx.Param("id"))
	if errors.HandleError(http.StatusBadRequest, parseErr, ctx) {
		return
	}

	entityName := GetEntityNameFromPath(ctx.FullPath())
	entityModelInterface := genericController.genericService.GetEntityModelInterface(entityName)
	entity, getEntityError := genericController.genericService.GetEntity(id, entityModelInterface, entityName, nil)
	if errors.HandleError(http.StatusNotFound, getEntityError, ctx) {
		return
	}

	userId := ctx.GetString("userId")
	userRoles := ctx.GetStringSlice("userRoles")
	errorDelete := genericController.genericService.DeleteEntityWithUser(id, entity, scoped, userId, userRoles...)
	if errorDelete != nil {
		statusCode := http.StatusInternalServerError // default
		if entityErr, ok := stderrors.AsType[*entityErrors.EntityError](errorDelete); ok {
			statusCode = entityErr.HTTPStatus
			if len(entityErr.Details) > 0 {
				respondDeleteRefusalWithDetails(ctx, entityErr)
				return
			}
		}
		if errors.HandleError(statusCode, errorDelete, ctx) {
			return
		}
	}

	// Skip enforcer cleanup if not initialized (e.g., in tests)
	if genericController.enforcer != nil {
		errPolicyLoading := genericController.enforcer.LoadPolicy()
		if errors.HandleError(http.StatusInternalServerError, errPolicyLoading, ctx) {
			return
		}

		resourceName := GetResourceNameFromPath(ctx.FullPath())

		_, errRemovingPolicy := genericController.enforcer.RemoveFilteredPolicy(1, "/api/v1/"+resourceName+"/"+id.String())
		if errors.HandleError(http.StatusInternalServerError, errRemovingPolicy, ctx) {
			return
		}
	}

	ctx.JSON(http.StatusNoContent, "Done")
}

// respondDeleteRefusalWithDetails answers a refused delete as HandleError
// does (error_code, error_message), with the refusal also in the shape
// HandleEntityError gives the other routes (error.code, error.message,
// error.details): a client reads one shape for every refusal.
func respondDeleteRefusalWithDetails(ctx *gin.Context, entityErr *entityErrors.EntityError) {
	ctx.AbortWithStatusJSON(entityErr.HTTPStatus, gin.H{
		"error_code":    entityErr.HTTPStatus,
		"error_message": entityErr.Error(),
		"error":         gin.H{"code": entityErr.Code, "message": entityErr.Message, "details": entityErr.Details},
	})
}
