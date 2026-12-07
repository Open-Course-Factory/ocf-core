package cron

import (
	"fmt"
	"os"
	"testing"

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
