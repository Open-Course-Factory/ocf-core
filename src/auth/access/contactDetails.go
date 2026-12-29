package access

import "github.com/gin-gonic/gin"

// CanSeeContactDetails is the one rule for who may read an account's email:
// the account itself and platform administrators. Every read that returns a
// user's email goes through it (/users/:id, /users/batch, class rosters), so
// none of them becomes the way around another. A roster also shows it to the
// class's managers (groupRegistration.rosterEmailRedactor).
func CanSeeContactDetails(c *gin.Context, userID string) bool {
	return userID == c.GetString("userId") || IsAdmin(c.GetStringSlice("userRoles"))
}
