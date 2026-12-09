package scenarioController

import (
	"log/slog"
	"os"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"soli/formations/src/cron"
	"soli/formations/src/scenarios/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// defaultPreparingPerServer is how many prepared runs build at once on one
// server when LAB_PREPARE_CONCURRENCY does not say otherwise.
const defaultPreparingPerServer = 3

// labPreparationPoll is how often the queue looks at its runs while it has
// work: a build that settled frees its slot within this delay.
const labPreparationPoll = 500 * time.Millisecond

// interruptedLaunchAfter is how long a preparation may be launching with no
// run yet: well past the longest lab creation the terminal service waits
// for. Past it, the launch died with the process that ran it.
const interruptedLaunchAfter = 15 * time.Minute

// launchOutcome is what launching one preparation gave: the status it moves
// to (preparing once a run exists, waiting to retry, or a final one), with
// the refusal's code and words, and the run.
type launchOutcome struct {
	status    string
	reason    string
	message   string
	sessionID *uuid.UUID
}

// labPreparationQueue starts the class preparations waiting in the database,
// at most perServer preparing at once on each server. A preparation holds
// its slot from its launch until its run's build settles: the setup scripts
// are the load being spread, not only the lab's creation.
//
// It is driven, not scheduled: startup and a request that adds or reads
// preparations kick it, and it polls only while some are open. The limit
// holds across ocf-core replicas: one replica at a time counts and claims
// (startWaiting).
type labPreparationQueue struct {
	db        *gorm.DB
	launch    func(models.LabPreparation) launchOutcome
	perServer int
	running   atomic.Bool
	stopped   atomic.Bool
	draining  sync.WaitGroup
}

func newLabPreparationQueue(db *gorm.DB, launch func(models.LabPreparation) launchOutcome) *labPreparationQueue {
	return &labPreparationQueue{db: db, launch: launch, perServer: preparingPerServer()}
}

// preparingPerServer reads LAB_PREPARE_CONCURRENCY, a positive number.
func preparingPerServer() int {
	if n, err := strconv.Atoi(os.Getenv("LAB_PREPARE_CONCURRENCY")); err == nil && n > 0 {
		return n
	}
	return defaultPreparingPerServer
}

// kick makes sure the queue is moving, unless it was stopped.
func (q *labPreparationQueue) kick() {
	if !q.stopped.Load() && q.running.CompareAndSwap(false, true) {
		q.draining.Add(1)
		go func() {
			defer q.draining.Done()
			q.drain()
		}()
	}
}

// stop stops the queue starting anything, and waits until it has stopped
// looking. Launches under way finish on their own.
func (q *labPreparationQueue) stop() {
	q.stopped.Store(true)
	q.draining.Wait()
}

// drain advances the queue until nothing is open. A kick that came in while
// it decided to stop finds running still set, so it looks once more.
func (q *labPreparationQueue) drain() {
	for {
		for !q.stopped.Load() && q.advance() {
			time.Sleep(labPreparationPoll)
		}
		q.running.Store(false)
		if !q.hasOpen() || !q.running.CompareAndSwap(false, true) {
			return
		}
	}
}

// advance settles the preparations whose build ended, starts waiting ones
// into the slots that freed, and reports whether any is still open.
func (q *labPreparationQueue) advance() bool {
	q.settlePreparing()
	q.startWaiting()
	return q.hasOpen()
}

func (q *labPreparationQueue) hasOpen() bool {
	var open int64
	if err := q.db.Model(&models.LabPreparation{}).Where("status IN ?", models.OpenLabPreparationStatuses).Count(&open).Error; err != nil {
		slog.Error("failed to count open lab preparations", "err", err)
		return false
	}
	return open > 0
}

// settlePreparing ends the preparations whose run left provisioning, and
// those whose launch was interrupted.
func (q *labPreparationQueue) settlePreparing() {
	var preparing []models.LabPreparation
	if err := q.db.Where("status = ?", models.LabPreparationPreparing).Find(&preparing).Error; err != nil {
		slog.Error("failed to read preparing lab preparations", "err", err)
		return
	}
	for _, p := range preparing {
		if status, reason := q.settledStatus(p); status != "" {
			q.finish(p.ID, models.LabPreparationPreparing, launchOutcome{status: status, reason: reason})
		}
	}
}

// settledStatus is the final status of a preparing preparation, with its
// reason, "" while it still builds: ready once its run is up, failed when the
// run's setup failed or ended, or when its launch never came back.
func (q *labPreparationQueue) settledStatus(p models.LabPreparation) (string, string) {
	if p.ScenarioSessionID == nil {
		if p.StartedAt != nil && time.Since(*p.StartedAt) > interruptedLaunchAfter {
			return models.LabPreparationFailed, "interrupted"
		}
		return "", ""
	}
	var run models.ScenarioSession
	if err := q.db.Select("status").First(&run, "id = ?", *p.ScenarioSessionID).Error; err != nil {
		return models.LabPreparationFailed, "run_gone"
	}
	switch run.Status {
	case "provisioning":
		return "", ""
	case "active", "in_progress":
		return models.LabPreparationReady, ""
	default:
		return models.LabPreparationFailed, run.Status
	}
}

// startWaiting claims, on each server, as many waiting preparations as it
// has free slots, oldest first, and launches each. One replica at a time
// counts and claims, so two cannot both fill the same free slots; the other
// skips this round and looks again at its next poll.
func (q *labPreparationQueue) startWaiting() {
	cron.OnOnePod(q.db, "Lab preparation start", q.claimFreeSlots)
}

func (q *labPreparationQueue) claimFreeSlots() {
	var servers []string
	if err := q.db.Model(&models.LabPreparation{}).Where("status = ?", models.LabPreparationWaiting).
		Distinct().Pluck("backend", &servers).Error; err != nil {
		slog.Error("failed to read the servers lab preparations wait for", "err", err)
		return
	}
	for _, server := range servers {
		var preparing int64
		q.db.Model(&models.LabPreparation{}).Where("status = ? AND backend = ?", models.LabPreparationPreparing, server).Count(&preparing)
		free := q.perServer - int(preparing)
		if free <= 0 {
			continue
		}
		var waiting []models.LabPreparation
		q.db.Where("status = ? AND backend = ?", models.LabPreparationWaiting, server).Order("created_at").Limit(free).Find(&waiting)
		for _, p := range waiting {
			if q.claim(p.ID) {
				go q.launchClaimed(p)
			}
		}
	}
}

// claim moves a waiting preparation to preparing, unless something else
// already did: the conditional update is the lock.
func (q *labPreparationQueue) claim(id uuid.UUID) bool {
	now := time.Now()
	result := q.db.Model(&models.LabPreparation{}).Where("id = ? AND status = ?", id, models.LabPreparationWaiting).
		Updates(map[string]any{"status": models.LabPreparationPreparing, "started_at": now})
	return result.Error == nil && result.RowsAffected == 1
}

// launchClaimed launches a claimed preparation and records what came of it.
// It runs outside any request, so a panic is caught here: it fails the
// preparation instead of the process.
func (q *labPreparationQueue) launchClaimed(p models.LabPreparation) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("a prepared launch panicked", "id", p.ID, "learner", p.UserID, "panic", r, "stack", string(debug.Stack()))
			q.finish(p.ID, models.LabPreparationPreparing, launchOutcome{status: models.LabPreparationFailed, reason: "start_failed"})
		}
	}()
	outcome := q.launch(p)
	if outcome.status == models.LabPreparationPreparing {
		q.db.Model(&models.LabPreparation{}).Where("id = ? AND status = ?", p.ID, models.LabPreparationPreparing).
			Updates(map[string]any{"scenario_session_id": outcome.sessionID, "reason": outcome.reason})
		return
	}
	q.finish(p.ID, models.LabPreparationPreparing, outcome)
}

// finish moves a preparation from status `from` to the outcome's status. A
// preparation put back to waiting is no longer started.
func (q *labPreparationQueue) finish(id uuid.UUID, from string, outcome launchOutcome) {
	updates := map[string]any{"status": outcome.status}
	// A run the learner already had keeps saying so once it is up.
	if outcome.reason != "" || outcome.status != models.LabPreparationReady {
		updates["reason"], updates["message"] = outcome.reason, outcome.message
	}
	if outcome.status == models.LabPreparationWaiting {
		updates["started_at"] = nil
	} else {
		updates["finished_at"] = time.Now()
	}
	if err := q.db.Model(&models.LabPreparation{}).Where("id = ? AND status = ?", id, from).Updates(updates).Error; err != nil {
		slog.Error("failed to record a lab preparation's outcome", "id", id, "err", err)
	}
}
