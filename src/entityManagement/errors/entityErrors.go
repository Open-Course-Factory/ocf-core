// Package errors provides standardized error types for the entity management system.
//
// All errors follow a consistent structure with error codes, HTTP status codes,
// and optional details for debugging.
//
// # Error Codes
//
// The following error codes are defined:
//   - ENT001: Entity not found (404)
//   - ENT002: Entity not registered in system (500)
//   - ENT003: Entity conversion failed (500)
//   - ENT004: Validation failed (400)
//   - ENT005: Database operation failed (500)
//   - ENT006: Unauthorized access (403)
//   - ENT007: Hook execution failed (500)
//   - ENT008: Invalid input data (400)
//   - ENT009: Invalid pagination parameters (400)
//   - ENT010: Invalid cursor (400)
//   - ENT011: Constraint violation / FK conflict (409)
//
// # Usage
//
// Create errors using the helper constructors:
//
//	err := errors.NewEntityNotFound("Course", courseID)
//	return nil, err
//
// Wrap existing errors:
//
//	if dbErr != nil {
//	    return errors.WrapDatabaseError(dbErr, "create entity")
//	}
//
// Check error types using errors.As:
//
//	var entityErr *errors.EntityError
//	if errors.As(err, &entityErr) {
//	    log.Printf("Error code: %s", entityErr.Code)
//	}
//
// # HTTP Response Format
//
// Errors are automatically converted to JSON by the HandleEntityError middleware:
//
//	{
//	  "error": {
//	    "code": "ENT001",
//	    "message": "Entity not found",
//	    "details": {
//	      "entityName": "Course",
//	      "id": "550e8400-e29b-41d4-a716-446655440000"
//	    }
//	  }
//	}
package errors

import (
	"errors"
	"fmt"
	"net/http"
)

// EntityError represents a standardized error in the entity management system.
// It includes a code for programmatic handling, a message for humans, and optional details.
type EntityError struct {
	Code       string         `json:"code"`              // Error code (e.g., "ENT001")
	Message    string         `json:"message"`           // Human-readable message
	HTTPStatus int            `json:"-"`                 // HTTP status code to return
	Details    map[string]any `json:"details,omitempty"` // Additional context
	Err        error          `json:"-"`                 // Wrapped error (if any)
}

// Error implements the error interface.
func (e *EntityError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s (%v)", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap returns the wrapped error for errors.Is/As support.
func (e *EntityError) Unwrap() error {
	return e.Err
}

// WithDetails adds details to the error (chainable). They reach the client
// as they are (HandleEntityError's error.details): never put in them what the
// caller may not see.
func (e *EntityError) WithDetails(key string, value any) *EntityError {
	if e.Details == nil {
		e.Details = make(map[string]any)
	}
	e.Details[key] = value
	return e
}

// Predefined error types for common scenarios

var (
	// ErrEntityNotFound indicates an entity was not found in the database
	ErrEntityNotFound = &EntityError{
		Code:       "ENT001",
		Message:    "Entity not found",
		HTTPStatus: http.StatusNotFound,
	}

	// ErrEntityNotRegistered indicates an entity type is not registered in the system
	ErrEntityNotRegistered = &EntityError{
		Code:       "ENT002",
		Message:    "Entity not registered in the system",
		HTTPStatus: http.StatusInternalServerError,
	}

	// ErrConversionFailed indicates DTO to entity conversion failed
	ErrConversionFailed = &EntityError{
		Code:       "ENT003",
		Message:    "Entity conversion failed",
		HTTPStatus: http.StatusInternalServerError,
	}

	// ErrValidationFailed indicates validation failed on input data
	ErrValidationFailed = &EntityError{
		Code:       "ENT004",
		Message:    "Validation failed",
		HTTPStatus: http.StatusBadRequest,
	}

	// ErrDatabaseError indicates a database operation failed
	ErrDatabaseError = &EntityError{
		Code:       "ENT005",
		Message:    "Database operation failed",
		HTTPStatus: http.StatusInternalServerError,
	}

	// ErrUnauthorized indicates the user is not authorized for the operation
	ErrUnauthorized = &EntityError{
		Code:       "ENT006",
		Message:    "Unauthorized access",
		HTTPStatus: http.StatusForbidden,
	}

	// ErrHookExecutionFailed indicates a hook failed to execute
	ErrHookExecutionFailed = &EntityError{
		Code:       "ENT007",
		Message:    "Hook execution failed",
		HTTPStatus: http.StatusInternalServerError,
	}

	// ErrInvalidInput indicates input data is invalid
	ErrInvalidInput = &EntityError{
		Code:       "ENT008",
		Message:    "Invalid input data",
		HTTPStatus: http.StatusBadRequest,
	}

	// ErrInvalidPagination indicates pagination parameters are invalid
	ErrInvalidPagination = &EntityError{
		Code:       "ENT009",
		Message:    "Invalid pagination parameters",
		HTTPStatus: http.StatusBadRequest,
	}

	// ErrInvalidCursor indicates the cursor is invalid or malformed
	ErrInvalidCursor = &EntityError{
		Code:       "ENT010",
		Message:    "Invalid cursor",
		HTTPStatus: http.StatusBadRequest,
	}

	// ErrConstraintViolation indicates a delete was blocked by FK constraints
	ErrConstraintViolation = &EntityError{
		Code:       "ENT011",
		Message:    "Cannot delete: foreign key constraint violation, entity is referenced by other records",
		HTTPStatus: http.StatusConflict,
	}

	// ErrStateConflict indicates the current state of an entity forbids the
	// requested write (an archived class enrolling a member, for instance).
	// A hook returning it reaches the client as 409 instead of the generic
	// hook-failure 500, which reads as "we broke" rather than "not any more".
	ErrStateConflict = &EntityError{
		Code:       "ENT012",
		Message:    "The entity's current state forbids this operation",
		HTTPStatus: http.StatusConflict,
	}
)

// Helper constructors for common error scenarios

// with returns a copy of the base error carrying details. The value receiver
// makes the copy explicit: the package-level sentinels are never mutated, so
// errors.Is(err, ErrX) keeps matching on Code/Message equality of the copy.
func (e EntityError) with(details map[string]any) *EntityError {
	e.Details = details
	return &e
}

// NewEntityNotFound creates an EntityNotFound error with entity details.
//
// Example:
//
//	return nil, errors.NewEntityNotFound("Course", courseID)
func NewEntityNotFound(entityName string, id any) *EntityError {
	return ErrEntityNotFound.with(map[string]any{"entityName": entityName, "id": fmt.Sprintf("%v", id)})
}

// NewEntityNotRegistered creates an EntityNotRegistered error with entity name.
func NewEntityNotRegistered(entityName string) *EntityError {
	return ErrEntityNotRegistered.with(map[string]any{"entityName": entityName})
}

// NewConversionError creates a ConversionFailed error with context.
func NewConversionError(entityName string, reason string) *EntityError {
	return ErrConversionFailed.with(map[string]any{"entityName": entityName, "reason": reason})
}

// NewValidationError creates a ValidationFailed error with field details.
func NewValidationError(field string, reason string) *EntityError {
	return ErrValidationFailed.with(map[string]any{"field": field, "reason": reason})
}

// WrapDatabaseError wraps a database error with context.
//
// This preserves the original error for errors.Is/As checks while adding
// structured details about the operation that failed.
//
// Example:
//
//	result := db.Create(&entity)
//	if result.Error != nil {
//	    return errors.WrapDatabaseError(result.Error, "create entity")
//	}
func WrapDatabaseError(dbErr error, operation string) *EntityError {
	err := ErrDatabaseError.with(map[string]any{"operation": operation, "original": dbErr.Error()})
	err.Err = dbErr
	return err
}

// NewForbiddenError is a 403 refusal whose message reaches the user as written.
// A hook refusing with a plain error would reach the client as the ENT007
// hook-failure 500, which reads as "we broke" rather than "you may not".
func NewForbiddenError(message string) *EntityError {
	err := ErrUnauthorized.with(map[string]any{"reason": message})
	err.Message = message
	return err
}

// NewConflictError is a 409 refusal, for a state that forbids the operation,
// whose message reaches the user as written.
func NewConflictError(message string) *EntityError {
	err := ErrStateConflict.with(map[string]any{"reason": message})
	err.Message = message
	return err
}

// NewUnauthorizedError creates an Unauthorized error with user and resource context.
func NewUnauthorizedError(userId string, resource string, action string) *EntityError {
	return ErrUnauthorized.with(map[string]any{"userId": userId, "resource": resource, "action": action})
}

// WrapHookError wraps a hook execution error with context.
//
// When a hook deliberately returns a structured *EntityError (e.g. a validation
// failure raised by a Before* hook), its HTTP status and code are preserved so
// the client sees the accurate status — a rejected field is a 400 client error,
// not a generic ENT007/500 hook failure. Only opaque hook errors are wrapped as
// ENT007.
func WrapHookError(hookName string, entityName string, hookErr error) *EntityError {
	if structured, ok := errors.AsType[*EntityError](hookErr); ok {
		return structured
	}

	err := ErrHookExecutionFailed.with(map[string]any{"hookName": hookName, "entityName": entityName, "original": hookErr.Error()})
	err.Err = hookErr
	return err
}

// NewInvalidInputError creates an InvalidInput error with field context.
func NewInvalidInputError(field string, value any, reason string) *EntityError {
	return ErrInvalidInput.with(map[string]any{"field": field, "value": fmt.Sprintf("%v", value), "reason": reason})
}

// NewInvalidPaginationError creates an InvalidPagination error with parameter details.
func NewInvalidPaginationError(param string, value any, reason string) *EntityError {
	return ErrInvalidPagination.with(map[string]any{"parameter": param, "value": fmt.Sprintf("%v", value), "reason": reason})
}

// NewInvalidCursorError creates an InvalidCursor error with cursor details.
func NewInvalidCursorError(cursor string, reason string) *EntityError {
	return ErrInvalidCursor.with(map[string]any{"cursor": cursor, "reason": reason})
}

// NewStateConflictError wraps the domain reason (a sentinel such as
// groupModels.ErrClassArchived) so errors.Is still finds it, and carries its
// text in the details for the client.
func NewStateConflictError(entityName string, reason error) *EntityError {
	err := ErrStateConflict.with(map[string]any{"entityName": entityName, "reason": reason.Error()})
	err.Err = reason
	return err
}

// NewConstraintViolationError creates a constraint violation error with details.
func NewConstraintViolationError(operation string, dbErr error) *EntityError {
	err := ErrConstraintViolation.with(map[string]any{"operation": operation, "original": dbErr.Error(), "fix": "Delete or reassign the referencing records before retrying"})
	err.Err = dbErr
	return err
}
