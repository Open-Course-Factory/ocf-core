package entityManagementInterfaces

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Filter is a list query parameter an entity turns into SQL itself. When the
// parameter has a value, or a Default, the generic list chains Scope into the
// page query and its count; an empty value without a Default is ignored, like
// an empty column filter. The parameter is never taken as a column filter.
type Filter struct {
	// Doc describes the parameter for the API documentation.
	Doc string
	// Scope receives a fresh query and returns conditions only: the framework
	// wraps them in parentheses and ANDs them with the read scopes, so an Or
	// stays inside them. Joins are lost, so reach other tables with a subquery.
	// value is the raw query string: bind it with ? placeholders, never
	// concatenate it into SQL.
	Scope func(q *gorm.DB, value string, c *gin.Context) *gorm.DB
	// Default is the value Scope gets when the request does not name the
	// parameter: a list that hides some rows unless asked for them.
	Default string
}
