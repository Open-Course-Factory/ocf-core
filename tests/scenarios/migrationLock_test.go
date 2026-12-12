package scenarios_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"soli/formations/src/cron"
)

// Two replicas starting together migrate one after the other: the second
// waits for the first's lock instead of skipping or racing it.
func TestOnePodAtATime_WaitsForTheReplicaHoldingTheLock_Postgres(t *testing.T) {
	db := postgresSchema(t)
	release := make(chan struct{})
	held := make(chan struct{})
	go func() {
		_ = db.Connection(func(conn *gorm.DB) error {
			conn.Exec("SELECT pg_advisory_lock(hashtext(?))", "migrations")
			close(held)
			<-release
			conn.Exec("SELECT pg_advisory_unlock(hashtext(?))", "migrations")
			return nil
		})
	}()
	<-held

	var ran atomic.Bool
	go cron.OnePodAtATime(db, "migrations", func() { ran.Store(true) })

	assert.Never(t, ran.Load, 300*time.Millisecond, 20*time.Millisecond, "the other replica holds the lock")
	close(release)
	require.Eventually(t, ran.Load, 5*time.Second, 20*time.Millisecond, "it runs once the lock is free")
}

func TestOnePodAtATime_WithoutPostgres_JustRuns(t *testing.T) {
	ran := false
	cron.OnePodAtATime(freshTestDB(t), "migrations", func() { ran = true })
	assert.True(t, ran)
}
