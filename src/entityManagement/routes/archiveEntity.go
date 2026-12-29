package controller

import (
	"errors"
	"net/http"
	"time"

	authErrors "soli/formations/src/auth/errors"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityErrors "soli/formations/src/entityManagement/errors"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/entityManagement/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func init() {
	ems.SetArchiveActionHandlerFactory(ArchiveActionFactory)
}

// ArchiveActionFactory builds the handler behind the synthesized
// POST /{entities}/:id/archive (archive=true) and /unarchive (archive=false)
// actions. It answers 200 with the entity's output DTO, 404 for an unknown id,
// 403 when a Before* hook refused with the permission-denied error, and 409
// when a Before* hook refused for any other reason.
func ArchiveActionFactory(entityName string, archive bool) entityManagementInterfaces.ActionHandlerFactory {
	return func(db *gorm.DB) gin.HandlerFunc {
		genericService := services.NewGenericService(db, nil)
		reader := genericController{genericService: genericService, entityRegistrationService: ems.GlobalEntityRegistrationService, db: db}
		return func(ctx *gin.Context) {
			id, err := uuid.Parse(ctx.Param("id"))
			if authErrors.HandleError(http.StatusBadRequest, err, ctx) {
				return
			}

			var at *time.Time
			if archive {
				now := time.Now()
				at = &now
			}

			entity, changed, err := genericService.SetArchived(entityName, id, at, ctx.GetString("userId"), ctx.GetStringSlice("userRoles"))
			if err != nil {
				respondArchiveError(ctx, err)
				return
			}
			if !changed {
				// The Before hooks admitted the caller, but an entity whose
				// update rule admits every member has none that refuse: answer
				// exactly as GET /:id does.
				reader.respondWithReadableEntity(ctx, entityName, id, genericService.GetEntityModelInterface(entityName), entity)
				return
			}

			dto, converted := genericService.GetEntityFromResult(entityName, entity)
			if converted {
				authErrors.HandleError(http.StatusInternalServerError, errors.New("could not convert entity to its output DTO"), ctx)
				return
			}
			dto, err = RowWithPermissions(ctx, entityName, entity, dto)
			if authErrors.HandleError(http.StatusInternalServerError, err, ctx) {
				return
			}
			ctx.JSON(http.StatusOK, dto)
		}
	}
}

// respondArchiveError answers a failed SetArchived. A refusal that carries a
// machine-readable reason (such as plan_lacks_lab_authoring) keeps it beside
// the message, as the custom routes answer it, so a client can tell why.
// NewForbiddenError repeats its message as its reason: that one adds nothing
// and the answer stays as it was.
func respondArchiveError(ctx *gin.Context, err error) {
	status := archiveErrorStatus(err)
	var structured *entityErrors.EntityError
	if errors.As(err, &structured) {
		if reason, ok := structured.Details["reason"].(string); ok && reason != structured.Message {
			ctx.JSON(status, gin.H{"error_code": status, "error_message": err.Error(), "reason": reason})
			return
		}
	}
	authErrors.HandleError(status, err, ctx)
}

// archiveErrorStatus maps a SetArchived error to its HTTP status. A hook that
// refused with an opaque error is a 409 (the row's state forbids the change);
// a structured EntityError keeps its own status, so the permission-denied
// sentinel surfaces as 403 and a missing row as 404.
func archiveErrorStatus(err error) int {
	var structured *entityErrors.EntityError
	if !errors.As(err, &structured) {
		return http.StatusInternalServerError
	}
	if structured.Code == entityErrors.ErrHookExecutionFailed.Code {
		return http.StatusConflict
	}
	return structured.HTTPStatus
}
