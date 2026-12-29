package test_tools

import (
	"strings"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
)

// EmailAccounts stands in for the identity provider a member hook finds an
// email in: every user id has the account AccountEmail(id), and any other
// address is unknown.
type EmailAccounts struct{}

const accountEmailDomain = "@accounts.test"

// AccountEmail is the email of userID's account in EmailAccounts.
func AccountEmail(userID string) string { return userID + accountEmailDomain }

func (EmailAccounts) GetUserByEmail(email string) (*casdoorsdk.User, error) {
	if id, ok := strings.CutSuffix(email, accountEmailDomain); ok {
		return &casdoorsdk.User{Id: id, Email: email}, nil
	}
	return nil, nil
}
