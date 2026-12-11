package scenarios_test

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
	"soli/formations/src/scenarios/services"
)

// A script may run for minutes without a word: its build says meanwhile that
// it lives, so the reaper only takes the runs whose build died with its process.
func TestBuildAlive_LongScript_KeepsItsRunFromTheReaper(t *testing.T) {
	every := services.BuildBeatEvery
	services.BuildBeatEvery = 10 * time.Millisecond
	t.Cleanup(func() { services.BuildBeatEvery = every })
	f := newLabRunFixture(t, true)
	// The lab's machines run their scripts side by side: one must not age the
	// run while another looks at it.
	var oneAtATime sync.Mutex
	f.tt.onExec = func(string) {
		oneAtATime.Lock()
		defer oneAtATime.Unlock()
		assert.NoError(t, f.db.Model(&models.ScenarioSession{}).Where("user_id = ?", f.learner).
			UpdateColumn("updated_at", time.Now().Add(-time.Hour)).Error)
		assert.Eventually(t, func() bool {
			var run models.ScenarioSession
			return f.db.First(&run, "user_id = ?", f.learner).Error == nil && time.Since(run.UpdatedAt) < time.Minute
		}, 10*time.Second, 5*time.Millisecond, "the build says it lives")
		reaped, err := services.CleanupStuckProvisioningSessions(f.db)
		assert.NoError(t, err)
		assert.Zero(t, reaped, "the build is running")
	}

	require.Equal(t, http.StatusOK, f.launch(t).Code)

	var run models.ScenarioSession
	require.NoError(t, f.db.First(&run, "user_id = ?", f.learner).Error)
	assert.Equal(t, "active", run.Status)
}
