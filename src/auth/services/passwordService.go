package services

import (
	"errors"
	"fmt"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
)

// PasswordService handles all password-related operations
type PasswordService struct{}

func NewPasswordService() *PasswordService {
	return &PasswordService{}
}

// SetUserPassword updates a user's password using Casdoor's SetPassword API.
// oldPassword is empty for password resets and required for user-initiated changes.
// Callers check newPassword with utils.ValidatePassword first, before any
// other side effect such as consuming a reset token.
func (s *PasswordService) SetUserPassword(userID, oldPassword, newPassword string) error {
	// Get user from Casdoor to get owner and name
	user, err := casdoorsdk.GetUserByUserId(userID)
	if err != nil {
		return fmt.Errorf("user not found: %w", err)
	}

	// Update password using Casdoor's SetPassword API
	// Note: oldPassword can be empty string for password reset scenarios
	success, err := casdoorsdk.SetPassword(user.Owner, user.Name, oldPassword, newPassword)
	if err != nil {
		return fmt.Errorf("failed to update password in Casdoor: %w", err)
	}

	if !success {
		return errors.New("password update was rejected by Casdoor")
	}

	return nil
}
