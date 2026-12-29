package authorization_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/entityManagement/hooks"
)

// A learning path's sync hook commits the edit itself, so it runs after every
// check of the edit and before nothing that could still refuse it: last of
// the path's Before-update hooks, after the save validation.
func TestLearningPathHooks_TheSyncRunsLastOfTheBeforeUpdateHooks(t *testing.T) {
	bootProductionEntitiesAndHooks(t)

	var names []string
	for _, hook := range hooks.GlobalHookRegistry.GetHooks("LearningPath", hooks.BeforeUpdate) {
		names = append(names, hook.GetName())
	}

	require.NotEmpty(t, names)
	assert.Equal(t, "learning_path_classes_sync", names[len(names)-1], "order: %v", names)
	assert.Contains(t, names, "learning_path_save")
}
