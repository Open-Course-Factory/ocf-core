package controller

import (
	"net/http"
	"reflect"
	"strings"

	"soli/formations/src/auth/errors"
	ems "soli/formations/src/entityManagement/entityManagementService"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// GetEntity handles GET requests for a single entity by ID with selective preloading
//
//	@Param	id		path	string	true	"Entity ID (UUID)"
//	@Param	include	query	string	false	"Comma-separated list of relations to preload (e.g., 'Chapters,Authors' or 'Chapters.Sections' for nested, use '*' for all relations)"
func (genericController genericController) GetEntity(ctx *gin.Context) {

	id, err := uuid.Parse(ctx.Param("id"))
	if errors.HandleError(http.StatusBadRequest, err, ctx) {
		return
	}

	// Parse include parameter for selective preloading
	// Format: ?include=Chapters,Authors or ?include=Chapters.Sections
	// Also supports case-insensitive: ?include=chapters,authors or ?include=chapters.sections
	var includes []string
	includeParam := ctx.Query("include")
	if includeParam != "" {
		// Split by comma and trim whitespace
		for rel := range strings.SplitSeq(includeParam, ",") {
			trimmed := strings.TrimSpace(rel)
			if trimmed != "" {
				// Normalize to title case for case-insensitive support
				// "chapters" -> "Chapters", "chapters.sections" -> "Chapters.Sections"
				normalized := normalizeIncludePath(trimmed)
				includes = append(includes, normalized)
			}
		}
	}

	entityName := GetEntityNameFromPath(ctx.FullPath())
	entityModelInterface := genericController.genericService.GetEntityModelInterface(entityName)
	entity, entityError := genericController.genericService.GetEntity(id, entityModelInterface, entityName, includes)
	if errors.HandleError(http.StatusNotFound, entityError, ctx) {
		return
	}

	genericController.respondWithReadableEntity(ctx, entityName, id, entityModelInterface, entity)
}

// respondWithReadableEntity answers a loaded row the way GET /:id does: a 404
// unless the caller may read it, then its output DTO through the entity's
// redactor. The archive no-op path answers through it too.
func (genericController genericController) respondWithReadableEntity(ctx *gin.Context, entityName string, id uuid.UUID, entityModelInterface any, entity any) {
	// Owner read-scope: a non-admin caller fetching another user's row gets the
	// same 404 as a missing row, so ownership is not disclosed and no owner-only
	// fields leak. Admins bypass per the entity's OwnershipConfig.
	if config := ownerReadScope(ctx, entityName); config != nil {
		userID := ctx.GetString("userId")
		owned := ownerMatchesCaller(entity, config.OwnerField, userID)
		if config.ArrayOwner {
			owned = ownerArrayContainsCaller(entity, config.OwnerField, userID)
		}
		if !owned {
			errors.HandleError(http.StatusNotFound, &errors.APIError{ErrorMessage: "Entity Not Found"}, ctx)
			return
		}
	}

	// Visibility scope: a non-admin caller fetching a flagged-off row gets the
	// same 404 as a missing row, so a hidden row's existence — and its fields —
	// are never disclosed. Admins bypass (visibilityScope returns nil for them).
	if vis := visibilityScope(ctx, entityName); vis != nil {
		if !entityBoolFieldIsTrue(entity, vis.Field) {
			errors.HandleError(http.StatusNotFound, &errors.APIError{ErrorMessage: "Entity Not Found"}, ctx)
			return
		}
	}

	readable, err := genericController.declaredReadAdmits(ctx, entityName, id, entity)
	if errors.HandleError(http.StatusInternalServerError, err, ctx) {
		return
	}
	if !readable {
		errors.HandleError(http.StatusNotFound, &errors.APIError{ErrorMessage: "Entity Not Found"}, ctx)
		return
	}

	allowed, err := genericController.mayReadItem(ctx, entityName, id, entity)
	if errors.HandleError(http.StatusInternalServerError, err, ctx) {
		return
	}
	if !allowed {
		errors.HandleError(http.StatusNotFound, &errors.APIError{ErrorMessage: "Entity Not Found"}, ctx)
		return
	}

	var entityDto any

	// Fast path: use typed operations (no reflect)
	if ops, ok := ems.GlobalEntityRegistrationService.GetEntityOps(entityName); ok {
		dto, err := ops.ConvertModelToDto(entity)
		if err != nil {
			errors.HandleError(http.StatusNotFound, &errors.APIError{ErrorMessage: "Entity Not Found"}, ctx)
			return
		}
		entityDto = dto
	} else {
		// Legacy reflect path
		entityModel := reflect.TypeOf(entityModelInterface)
		entityValue := reflect.ValueOf(entity)

		if entityValue.Elem().Type().ConvertibleTo(entityModel) {
			convertedEntity := entityValue.Elem().Convert(entityModel)

			item := convertedEntity.Interface()

			var errEntityDto bool
			entityDto, errEntityDto = genericController.genericService.GetEntityFromResult(entityName, item)

			if errEntityDto {
				errors.HandleError(http.StatusNotFound, &errors.APIError{ErrorMessage: "Entity Not Found"}, ctx)
				return
			}
		}
	}

	dtos := []any{entityDto}
	if errors.HandleError(http.StatusInternalServerError, fillRowPermissions(entityName, callerOf(ctx), []any{entity}, dtos), ctx) {
		return
	}
	entityDto = dtos[0]

	// Apply per-entity DTO redactor if registered (e.g. strip sensitive
	// step / question content from non-manager users on scenarios). The
	// controller's *gorm.DB is passed explicitly so the redactor can run
	// authorization queries (CanManageScenario, etc.).
	if redactor, ok := ems.GlobalEntityRegistrationService.GetDtoRedactor(entityName); ok {
		if err := redactor(ctx, &entityDto, genericController.db); err != nil {
			errors.HandleError(http.StatusInternalServerError, err, ctx)
			return
		}
	}

	ctx.JSON(http.StatusOK, entityDto)
}
