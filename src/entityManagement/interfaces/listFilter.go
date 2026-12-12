package entityManagementInterfaces

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Filter is a list query parameter an entity turns into SQL itself. When the
// parameter has a value, the generic list chains Scope into the page query and
// its count; an empty value is ignored, like an empty column filter. The
// parameter is never taken as a column filter.
type Filter struct {
	// Doc describes the parameter for the API documentation.
	Doc   string
	Scope func(q *gorm.DB, value string, c *gin.Context) *gorm.DB
}
