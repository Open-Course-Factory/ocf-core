package cron

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// One replica: there is no other to run the tick, so it always runs.
func TestOnOnePod_RunsOnSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	ran := 0
	OnOnePod(db, "a job", func() { ran++ })
	assert.Equal(t, 1, ran)
}

// Several replicas on PostgreSQL: a tick is skipped while another replica
// runs the same job, and runs once it is done; another job is not held up.
func TestOnOnePod_SkipsATickWhileAnotherPodRunsTheJob(t *testing.T) {
	db := postgresForLocks(t)

	ran := map[string]int{}
	tick := func(name string) func() { return func() { ran[name]++ } }
	OnOnePod(db, "job A", func() {
		// While this pod runs job A, another pod's ticks:
		OnOnePod(db, "job A", tick("job A"))
		OnOnePod(db, "job B", tick("job B"))
	})
	assert.Equal(t, 0, ran["job A"], "another pod runs job A: the tick is skipped")
	assert.Equal(t, 1, ran["job B"], "job B has its own lock")

	OnOnePod(db, "job A", tick("job A"))
	assert.Equal(t, 1, ran["job A"], "the lock is released after the tick")
}

func TestOnOnePodOutsideATransaction_RunsOnSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	ran := 0
	onOnePodOutsideATransaction(db, "a job", func() { ran++ })
	assert.Equal(t, 1, ran)
}

// The same guard as onOnePod, held by a session lock rather than a
// transaction: the job calls other servers, and no transaction stays open
// while it waits on them.
func TestOnOnePodOutsideATransaction_SkipsATickWhileAnotherPodRunsTheJob(t *testing.T) {
	db := postgresForLocks(t)

	ran := 0
	inTransaction := true
	onOnePodOutsideATransaction(db, "job C", func() {
		var open int64
		db.Raw("SELECT count(*) FROM pg_stat_activity WHERE state = 'idle in transaction' AND datname = current_database()").Scan(&open)
		inTransaction = open > 0
		onOnePodOutsideATransaction(db, "job C", func() { ran++ })
	})
	assert.False(t, inTransaction, "no transaction is held while the job runs")
	assert.Equal(t, 0, ran, "another pod runs job C: the tick is skipped")

	onOnePodOutsideATransaction(db, "job C", func() { ran++ })
	assert.Equal(t, 1, ran, "the lock is released after the tick")
}

// postgresForLocks connects to the test PostgreSQL the way the other
// PostgreSQL tests do (POSTGRES_* variables, CI's defaults), and skips when
// there is none: the guard is a PostgreSQL advisory lock.
func postgresForLocks(t *testing.T) *gorm.DB {
	t.Helper()
	env := func(key, def string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}
	dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable connect_timeout=5",
		env("POSTGRES_HOST", "localhost"), env("POSTGRES_PORT", "5432"), env("POSTGRES_USER", "postgres"),
		env("POSTGRES_PASSWORD", "postgres"), env("POSTGRES_DB", "ocf_test"))
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Skipf("PostgreSQL not available: %v", err)
	}
	sqlDB, err := db.DB()
	require.NoError(t, err)
	if err := sqlDB.Ping(); err != nil {
		t.Skipf("PostgreSQL ping failed: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

// Two replicas start their migrations at once: the second waits on the lock
// until the first is done, never running beside it, and the lock is free once
// both have run.
func TestOnePodAtATime_SecondReplicaWaitsForTheFirst(t *testing.T) {
	db := postgresForLocks(t)
	const name = "startup migrations"
	firstIn, releaseFirst, secondIn := make(chan struct{}), make(chan struct{}), make(chan struct{})
	firstDone, secondDone := make(chan struct{}), make(chan struct{})

	go func() {
		OnePodAtATime(db, name, func() { close(firstIn); <-releaseFirst })
		close(firstDone)
	}()
	<-firstIn
	go func() {
		OnePodAtATime(db, name, func() { close(secondIn) })
		close(secondDone)
	}()

	assert.Eventually(t, func() bool { return advisoryLockWaiters(t, db) > 0 }, 5*time.Second, 10*time.Millisecond,
		"the second replica waits on the lock")
	select {
	case <-secondIn:
		t.Fatal("the second replica ran while the first held the lock")
	default:
	}

	close(releaseFirst)
	waitFor(t, firstDone, "the first replica finishes")
	assert.Eventually(t, func() bool {
		select {
		case <-secondIn:
			return true
		default:
			return false
		}
	}, 5*time.Second, 10*time.Millisecond, "the second replica runs once the first is done")
	waitFor(t, secondDone, "the second replica finishes")

	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		var free bool
		if err := conn.Raw("SELECT pg_try_advisory_lock(hashtext(?))", name).Row().Scan(&free); err != nil {
			return err
		}
		assert.True(t, free, "the lock is released after fn")
		return conn.Exec("SELECT pg_advisory_unlock(hashtext(?))", name).Error
	}))
}

// waitFor fails the test when done is not closed within five seconds.
func waitFor(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal(what + ": still waiting after 5s")
	}
}

// advisoryLockWaiters counts the sessions waiting on an advisory lock.
func advisoryLockWaiters(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var waiting int64
	require.NoError(t, db.Raw("SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted").Scan(&waiting).Error)
	return waiting
}
