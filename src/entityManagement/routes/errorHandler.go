package controller

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
	entityErrors "soli/formations/src/entityManagement/errors"
)

// HandleEntityError is a centralized error handler for entity management routes.
// It converts EntityError types into appropriate HTTP responses with consistent JSON format.
//
// Usage in route handlers:
//
//	if err != nil {
//	    HandleEntityError(ctx, err)
//	    return
//	}
func HandleEntityError(ctx *gin.Context, err error) {
	if _, explained := errors.AsType[*entityErrors.EntityError](err); !explained && isUniqueViolation(err) {
		// A hook checks the rule first; this is the write that lost a race
		// against another passing the same check. An EntityError keeps its
		// own message.
		err = entityErrors.NewConflictError("Another entry already holds this value: reload and try again")
	}

	// Check if it's an EntityError
	if entityErr, ok := errors.AsType[*entityErrors.EntityError](err); ok {
		ctx.JSON(entityErr.HTTPStatus, gin.H{
			"error": gin.H{
				"code":    entityErr.Code,
				"message": entityErr.Message,
				"details": entityErr.Details,
			},
		})
		return
	}

	// Fallback for unknown errors
	ctx.JSON(http.StatusInternalServerError, gin.H{
		"error": gin.H{
			"code":    "ERR000",
			"message": "Internal server error",
			"details": gin.H{
				"original": err.Error(),
			},
		},
	})
}

// isUniqueViolation says a unique index refused the write: PostgreSQL's
// unique_violation, or SQLite's (the test database) refusal, which has no code.
func isUniqueViolation(err error) bool {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pgErr.Code == "23505"
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}
