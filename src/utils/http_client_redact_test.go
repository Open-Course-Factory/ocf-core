package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The debug log of a request never carries a credential.
func TestHeadersForLog_CredentialsRedacted(t *testing.T) {
	logged := headersForLog(map[string]string{
		"X-API-Key":     "admin-secret",
		"Authorization": "Bearer token",
		"X-Session-Key": "session-secret",
		"Content-Type":  "application/json",
	})

	assert.Equal(t, map[string]string{
		"X-API-Key":     "[redacted]",
		"Authorization": "[redacted]",
		"X-Session-Key": "[redacted]",
		"Content-Type":  "application/json",
	}, logged)
}
