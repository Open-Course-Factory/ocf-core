package entityManagement_tests

import (
	"encoding/json"
	"net/http"
	"testing"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	entityErrors "soli/formations/src/entityManagement/errors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusingInItsOwnWords is an owner rule that words its refusal, as a
// plan-gated create does. Embedding the rule drops Owner's CreatorStamp, so a
// create naming another author is refused.
type refusingInItsOwnWords struct {
	access.Rule
	refusal error
}

func (r refusingInItsOwnWords) RefusalFor(access.Caller, any) error { return r.refusal }

// refusalBody is how the generic handlers answer an EntityError.
type refusalBody struct {
	Error struct {
		Message string         `json:"message"`
		Details map[string]any `json:"details"`
	} `json:"error"`
}

// createNoteAuthoredBy is user-A's POST of a note naming author, under the
// worded owner rule: the answer, its body and how many rows the table holds.
func createNoteAuthoredBy(t *testing.T, author string, refusal error) (int, refusalBody, int64) {
	t.Helper()
	rule := refusingInItsOwnWords{Rule: rules.Owner("AuthorID"), refusal: refusal}
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Create: rule}, readRuleNoteOutput)

	w := sendRuleNote(readRuleNoteRouter(db, "user-A", "member"), "POST", "/api/v1/read-rule-notes", `{"author_id":"`+author+`","label":"note"}`)

	var body refusalBody
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	var rows int64
	require.NoError(t, db.Model(&ReadRuleNote{}).Count(&rows).Error)
	return w.Code, body, rows
}

func TestRuleRefusal_RefusedCreate_AnswersTheRulesOwnErrorWithItsDetails(t *testing.T) {
	refusal := entityErrors.NewForbiddenError("your plan does not allow this").WithDetails("denied_reason", "no_plan")

	status, body, rows := createNoteAuthoredBy(t, "user-B", refusal)

	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "your plan does not allow this", body.Error.Message)
	assert.Equal(t, "no_plan", body.Error.Details["denied_reason"])
	assert.Zero(t, rows)
}

func TestRuleRefusal_NilRefusal_KeepsTheGenericRefusal(t *testing.T) {
	status, body, rows := createNoteAuthoredBy(t, "user-B", nil)

	assert.Equal(t, http.StatusForbidden, status)
	assert.Contains(t, body.Error.Message, "permission denied on this ReadRuleNote")
	assert.Zero(t, rows)
}

func TestRuleRefusal_AdmittedCreate_IsNotRefused(t *testing.T) {
	refusal := entityErrors.NewForbiddenError("your plan does not allow this")

	status, _, rows := createNoteAuthoredBy(t, "user-A", refusal)

	assert.Equal(t, http.StatusCreated, status)
	assert.EqualValues(t, 1, rows)
}
