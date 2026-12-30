package authorization_tests

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

// Naming as parent a class the caller may not manage answers as naming a
// class that does not exist: the answer must not tell its existence, its
// organization or its shape.
func TestClassParent_ClassTheCallerCannotManage_AnswersAsAMissingClass(t *testing.T) {
	stack := newProductionMatrixStack(t)
	w := stack.freshRightsWorld(t)
	missing := uuid.Must(uuid.NewV7())
	for _, parent := range []struct {
		name string
		id   uuid.UUID
	}{{"a class of École they cannot read", w.classB}, {"a sub-class", w.classSub}} {
		for _, req := range []func(parent uuid.UUID) matrixRequest{
			func(parent uuid.UUID) matrixRequest {
				return matrixRequest{http.MethodPatch, rowPath("ClassGroup", w.classA), map[string]any{"parent_group_id": parent}}
			},
			func(parent uuid.UUID) matrixRequest {
				return matrixRequest{http.MethodPost, "/api/v1/class-groups", map[string]any{"name": "new-group", "display_name": "New", "organization_id": w.ecole, "max_members": 10, "parent_group_id": parent}}
			},
		} {
			existingCode, existingBody := stack.do(t, mxTeacherA, req(parent.id))
			missingCode, missingBody := stack.do(t, mxTeacherA, req(missing))
			assert.Equal(t, missingCode, existingCode, "%s: %s", parent.name, existingBody)
			assert.Equal(t, missingBody, existingBody, parent.name)
		}
	}
}

// The archive preview of a class the caller may not read answers as for a
// missing class.
func TestArchivePreview_ClassTheCallerCannotRead_AnswersAsAMissingClass(t *testing.T) {
	stack := newProductionMatrixStack(t)
	w := stack.freshRightsWorld(t)
	preview := func(id uuid.UUID) matrixRequest {
		return matrixRequest{http.MethodGet, rowPath("ClassGroup", id) + "/archive-preview", nil}
	}

	existingCode, existingBody := stack.do(t, mxOutsider, preview(w.classA))
	missingCode, missingBody := stack.do(t, mxOutsider, preview(uuid.Must(uuid.NewV7())))

	assert.Equal(t, http.StatusNotFound, missingCode)
	assert.Equal(t, missingCode, existingCode)
	assert.Equal(t, missingBody, existingBody)
}
