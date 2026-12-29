package entityManagement_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	"soli/formations/src/entityManagement/services"
)

// Internal code writes an owner-only entity by stating it acts as the system;
// the same write with an empty user is refused.
func TestSystemWrites_OwnerRule_PassAsSystemAndRefuseAnEmptyUser(t *testing.T) {
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("AuthorID")}, readRuleNoteOutput)
	note := seedReadRuleNote(t, db, "user-B", "B one")
	svc := services.NewGenericService(db, nil)

	_, err := svc.CreateEntityWithUser(noteInput{AuthorID: "user-B", Label: "by nobody"}, "ReadRuleNote", "")
	assert.Error(t, err, "a create with no user passes")
	created, err := svc.CreateEntityAsSystem(noteInput{AuthorID: "user-B", Label: "by the system"}, "ReadRuleNote")
	require.NoError(t, err)
	assert.Equal(t, "user-B", created.(*ReadRuleNote).AuthorID, "the system keeps the owner it names")

	edit := map[string]any{"label": "edited"}
	assert.Error(t, svc.EditEntityWithUser(note.ID, "ReadRuleNote", &ReadRuleNote{}, edit, ""), "an edit with no user passes")
	require.NoError(t, svc.EditEntityAsSystem(note.ID, "ReadRuleNote", &ReadRuleNote{}, edit))
	got, _ := reloadRuleNote(t, db, note)
	assert.Equal(t, "edited", got.Label)

	assert.Error(t, svc.DeleteEntityWithUser(note.ID, ReadRuleNote{}, true, ""), "a delete with no user passes")
	require.NoError(t, svc.DeleteEntityAsSystem(note.ID, ReadRuleNote{}, true))
	_, kept := reloadRuleNote(t, db, note)
	assert.False(t, kept)
}
