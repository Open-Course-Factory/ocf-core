package dto

import (
	"time"

	"soli/formations/src/auth/access"

	"github.com/google/uuid"
)

// SshKeyOutput names no private key field: the key is write-only and is never
// echoed back.
type SshKeyOutput struct {
	access.WithPermissions
	ID        uuid.UUID `json:"id"`
	KeyName   string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type CreateSshKeyInput struct {
	KeyName    string `binding:"required" json:"name" mapstructure:"name"`
	PrivateKey string `binding:"required" json:"private_key" mapstructure:"private_key"`
}

type EditSshKeyInput struct {
	KeyName *string `binding:"required" mapstructure:"name"`
}
