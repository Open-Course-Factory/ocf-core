package scenarios_test

// What becomes of a class's lab preparation when the learner's launch does not
// simply succeed: tt-backend busy with another of their runs, the launch
// refused, a launch that never came back, a run gone; and a class that does
// not exist.

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"soli/formations/src/scenarios/models"
)

// eventuallyStatus waits until the learner's preparation has status.
func (f classPrepareFixture) eventuallyStatus(t *testing.T, learner, status string) models.LabPreparation {
	t.Helper()
	var last models.LabPreparation
	require.Eventually(t, func() bool {
		last = f.preparations(t)[learner]
		return last.Status == status
	}, 10*time.Second, 50*time.Millisecond, "the learner's preparation becomes %s", status)
	return last
}

// tt-backend answers 429 while another lab of the learner's is starting: the
// preparation waits and is launched again, instead of failing.
func TestPrepareClassLab_AnotherRunStarting_WaitsAndLaunchesAgain(t *testing.T) {
	f := newClassPrepareFixture(t)
	f.tt.mu.Lock()
	f.tt.labStatus, f.tt.labStatusBody = http.StatusTooManyRequests, `{"error":"lab_run_in_progress"}`
	f.tt.onLab = func() { // the next lab run is answered as usual
		f.tt.mu.Lock()
		f.tt.labStatus, f.tt.labStatusBody = 0, ""
		f.tt.mu.Unlock()
	}
	f.tt.mu.Unlock()

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)
	require.Equal(t, http.StatusAccepted, code, string(body))

	f.eventuallyStatus(t, f.learner, models.LabPreparationReady)
	f.tt.mu.Lock()
	defer f.tt.mu.Unlock()
	assert.Len(t, f.tt.labBodies, 2, "launched again after the 429")
}

// A launch the check let through but the launch itself refused (tt-backend
// refusing the run for the key's budget) keeps the launch's reason and
// message.
func TestPrepareClassLab_LaunchRefused_KeepsItsReasonAndMessage(t *testing.T) {
	f := newClassPrepareFixture(t)
	f.tt.labRefusals = 5 // tt-backend refuses the run for the key's budget, again after the refresh

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)
	require.Equal(t, http.StatusAccepted, code, string(body))

	prepared := f.eventuallyStatus(t, f.learner, models.LabPreparationFailed)
	assert.Equal(t, "budget_exhausted", prepared.Reason, "the launch's own reason is kept")
	assert.Contains(t, prepared.Message, "budget_cpu_exceeded")
}

// seedPreparing stores the learner's preparation as launching since startedAt,
// on the run runID when not nil.
func (f classPrepareFixture) seedPreparing(t *testing.T, startedAt time.Time, runID *uuid.UUID) {
	t.Helper()
	require.NoError(t, f.db.Create(&models.LabPreparation{GroupID: f.groupID, ScenarioID: f.lab.ID, UserID: f.learner,
		RequestedBy: f.trainer, Backend: "local", Status: models.LabPreparationPreparing, StartedAt: &startedAt,
		ScenarioSessionID: runID}).Error)
	// Runs before the fixture's cleanup, which waits for every preparation to
	// settle: one this test left launching would hold it forever.
	t.Cleanup(func() { f.db.Where("user_id = ?", f.learner).Delete(&models.LabPreparation{}) })
}

// A launch that never came back, its replica gone, fails as interrupted once
// it is past the time a launch may take; a recent one is left launching.
func TestPrepareClassLab_LaunchThatNeverCameBack_FailsAsInterrupted(t *testing.T) {
	f := newClassPrepareFixture(t)
	f.seedPreparing(t, time.Now().Add(-16*time.Minute), nil)

	prepared := f.eventuallyStatus(t, f.learner, models.LabPreparationFailed) // reading it moves the queue
	assert.Equal(t, "interrupted", prepared.Reason)
}

func TestPrepareClassLab_RecentLaunchWithoutItsRunYet_StillLaunching(t *testing.T) {
	f := newClassPrepareFixture(t)
	f.seedPreparing(t, time.Now(), nil)

	assert.Never(t, func() bool { return f.preparations(t)[f.learner].Status != models.LabPreparationPreparing },
		time.Second, 100*time.Millisecond)
}

// A preparation whose run was deleted fails as run_gone.
func TestPrepareClassLab_RunGone_FailsAsRunGone(t *testing.T) {
	f := newClassPrepareFixture(t)
	gone := uuid.New()
	f.seedPreparing(t, time.Now(), &gone)

	prepared := f.eventuallyStatus(t, f.learner, models.LabPreparationFailed)
	assert.Equal(t, "run_gone", prepared.Reason)
}

// A class that does not exist is not found, whatever the lab.
func TestPrepareClassLab_UnknownClass_NotFound(t *testing.T) {
	f := newClassPrepareFixture(t)
	f.groupID = uuid.New()

	code, body := f.call(t, http.MethodPost, "prepare", f.trainer)

	assert.Equal(t, http.StatusNotFound, code)
	assert.True(t, strings.Contains(string(body), "class not found"), string(body))
}
