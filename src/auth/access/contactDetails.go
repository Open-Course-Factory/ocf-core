package access

import "github.com/gin-gonic/gin"

// CanSeeContactDetails decides who may read an account's email on a lookup by
// user id (/users/:id, /users/batch) and on a class roster: the account itself
// and platform administrators. Sharing it keeps one lookup from becoming the
// way around another. A roster also shows it to the class's managers
// (groupRegistration.rosterEmailRedactor).
func CanSeeContactDetails(c *gin.Context, userID string) bool {
	callerID := c.GetString("userId")
	return (callerID != "" && userID == callerID) || IsAdmin(c.GetStringSlice("userRoles"))
}
