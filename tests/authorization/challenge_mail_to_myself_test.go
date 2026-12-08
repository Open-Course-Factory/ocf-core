package authorization_tests

import (
	"net/http"
	"testing"
	"time"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	userController "soli/formations/src/auth/routes/usersRoutes"
	scenarioModels "soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/routes/challengeMailRoutes"
	scenarioServices "soli/formations/src/scenarios/services"
)

// mailTestStack answers every Casdoor lookup with emails[id], and hands the
// mails the test action sends to the returned mailer.
func mailTestStack(t *testing.T, emails map[string]string) (*matrixStack, *recordingMailer) {
	t.Helper()
	stack := subscriberStack(t)
	mailer := &recordingMailer{}
	prevLookup, prevMailer := userController.LookupCasdoorUser, challengeMailRoutes.NewChallengeMailer
	t.Cleanup(func() {
		userController.LookupCasdoorUser, challengeMailRoutes.NewChallengeMailer = prevLookup, prevMailer
	})
	userController.LookupCasdoorUser = func(id string) (*casdoorsdk.User, error) {
		return &casdoorsdk.User{Id: id, Email: emails[id]}, nil
	}
	challengeMailRoutes.NewChallengeMailer = func(*gorm.DB) scenarioServices.ChallengeMailer { return mailer }
	return stack, mailer
}

// The test mail goes to the calling administrator's own address, whatever the
// body says, and touches neither the mailing log nor the list.
func TestChallengeWeeklyMailTest_MailsTheCallingAdminOnly_RecordsNothing(t *testing.T) {
	stack, mailer := mailTestStack(t, map[string]string{mxAdmin: "operator@example.com"})
	reader := confirmedSubscriber(t, stack.db, mailer, "reader@example.com", "fr")
	mailer.sent = nil
	seedChallenge(t, stack.db, 3, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Minute))
	path := "/api/v1/challenges/" + challengeIDOf(t, stack.db, 3) + "/weekly-mail-test"

	code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodPost, path: path, body: map[string]any{"lang": "en", "email": "someone@example.com"}})
	require.Equal(t, http.StatusOK, code, body)
	assert.JSONEq(t, `{"sent_to":"operator@example.com"}`, body)
	require.Len(t, mailer.sent, 1)
	assert.Equal(t, "operator@example.com", mailer.sent[0].to)
	assert.Equal(t, "Challenge #3: The server", mailer.sent[0].subject)
	assert.Contains(t, mailer.sent[0].html, scenarioServices.WeeklyMailPreviewToken)

	var mailings int64
	require.NoError(t, stack.db.Model(&scenarioModels.ChallengeMailing{}).Count(&mailings).Error)
	assert.Zero(t, mailings)
	assert.Equal(t, reader.LastSentNumber, subscriberOf(t, stack.db, "reader@example.com").LastSentNumber)

	code, body = stack.do(t, mxAdmin, matrixRequest{method: http.MethodPost, path: path, body: map[string]any{"lang": "de"}})
	assert.Equal(t, http.StatusBadRequest, code, body)
	code, body = stack.do(t, mxLearner, matrixRequest{method: http.MethodPost, path: path, body: map[string]any{"lang": "fr"}})
	assert.Equal(t, http.StatusForbidden, code, body)
	assert.Len(t, mailer.sent, 1)
}

func TestChallengeWeeklyMailTest_AdminWithoutAddress_Refused(t *testing.T) {
	stack, mailer := mailTestStack(t, map[string]string{})
	seedChallenge(t, stack.db, 3, scenarioModels.ScenarioMachineLocal, time.Now().Add(-time.Minute))
	path := "/api/v1/challenges/" + challengeIDOf(t, stack.db, 3) + "/weekly-mail-test"

	code, body := stack.do(t, mxAdmin, matrixRequest{method: http.MethodPost, path: path, body: map[string]any{"lang": "fr"}})
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Empty(t, mailer.sent)
}
