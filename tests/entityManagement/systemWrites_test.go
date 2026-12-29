package entityManagement_tests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	"soli/formations/src/entityManagement/hooks"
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

// An archive the platform makes itself (the class auto-archive cron, an
// organization's cascade) reaches its hooks as the system, with no user.
func TestSystemWrites_SetArchivedAsSystem_ArchivesAndTellsHooksItIsTheSystem(t *testing.T) {
	env := setupArchivableEnv(t, "(GET|POST|PATCH|DELETE)")
	thing := env.createThing(t, "expired")
	recorder := registerRecordingHook(t, "system-archive-recorder", nil, hooks.BeforeArchive)
	now := time.Now()

	_, changed, err := services.NewGenericService(env.db, nil).SetArchivedAsSystem(archivableEntityName, thing.ID, &now)

	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, env.reload(t, thing.ID).IsArchived())
	require.Len(t, recorder.seen, 1)
	assert.True(t, recorder.seen[0].System)
	assert.Empty(t, recorder.seen[0].UserID)
}

// A system create that names no owner stays without one: the system has no
// user id to stamp, and an owner list holding "" is no owner either.
func TestSystemWrites_CreateNamingNoOwner_StaysWithoutOwner(t *testing.T) {
	db := registerRuleNote(t, access.EntityAccess{Read: rules.AnyMember(), Write: rules.Owner("OwnerIDs")}, readRuleNoteOutput)

	created, err := services.NewGenericService(db, nil).CreateEntityAsSystem(noteInput{Label: "ownerless"}, "ReadRuleNote")

	require.NoError(t, err)
	var stored ReadRuleNote
	require.NoError(t, db.First(&stored, "id = ?", created.(*ReadRuleNote).ID).Error)
	assert.Empty(t, stored.OwnerIDs)
}
