package access

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func contactDetailsCaller(userID string, roles ...string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("userId", userID)
	c.Set("userRoles", roles)
	return c
}

func TestCanSeeContactDetails_NoCallerAndNoAccountID_Refused(t *testing.T) {
	assert.False(t, CanSeeContactDetails(contactDetailsCaller(""), ""))
}

func TestCanSeeContactDetails_SelfAndAdmin_Allowed(t *testing.T) {
	assert.True(t, CanSeeContactDetails(contactDetailsCaller("u1", "member"), "u1"))
	assert.True(t, CanSeeContactDetails(contactDetailsCaller("admin", "administrator"), "u1"))
	assert.False(t, CanSeeContactDetails(contactDetailsCaller("u2", "member"), "u1"))
}
