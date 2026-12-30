package authorization_tests

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

// An outsider who may not read a row gets, on a write, the answer a missing
// id gets: a 403 would tell them the row exists.
func TestEntityWrite_OutsiderOnAnUnreadableRow_AnswersAsAMissingRow(t *testing.T) {
	stack := newProductionMatrixStack(t)
	w := stack.freshRightsWorld(t)
	missing := uuid.Must(uuid.NewV7())
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		var body any
		if method == http.MethodPatch {
			body = map[string]any{"display_name": "Renamed"}
		}
		existingCode, existingBody := stack.do(t, mxOutsider, matrixRequest{method, rowPath("Organization", w.ecole), body})
		missingCode, missingBody := stack.do(t, mxOutsider, matrixRequest{method, rowPath("Organization", missing), body})

		assert.Equal(t, http.StatusNotFound, missingCode, method)
		assert.Equal(t, missingCode, existingCode, "%s École by an outsider", method)
		assert.Equal(t, strings.ReplaceAll(missingBody, missing.String(), "<id>"), strings.ReplaceAll(existingBody, w.ecole.String(), "<id>"), method)
	}
}
