package dto

import (
	"time"

	"soli/formations/src/auth/access"

	"github.com/google/uuid"
)

type SshKeyOutput struct {
	access.WithPermissions
	Id        uuid.UUID `json:"id"`
	KeyName   string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type CreateSshKeyInput struct {
	Name       string   `binding:"required" json:"name" mapstructure:"name"`
	PrivateKey string   `binding:"required" json:"private_key" mapstructure:"private_key"`
	UserId     []string `binding:"required"`
}

type EditSshKeyInput struct {
	KeyName string `binding:"required" mapstructure:"name"`
}
